// smart.go — colector SMART: lsblk -J para inventario + smartctl -j por disco.
// smartctl -a es MUY lento: intervalo 10 min y timeout 60 s por disco.
// Las temperaturas se complementan con el colector de sensores (30 s).
package collectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

// Solo dispositivos físicos: la whitelist admite discos SATA/SAS/IDE/virtio/
// Xen/NVMe/eMMC y la blacklist excluye explícitamente seudo-dispositivos
// (zvols ZFS, loop, ram, device-mapper, ópticos, floppy) y las particiones
// hardware de eMMC (boot0/boot1/rpmb), que no son discos usables.
var (
	physDiskRe     = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme\d+n\d+|mmcblk\d+)$`)
	excludedDiskRe = regexp.MustCompile(`^(zd\d+|loop\d+|ram\d+|dm-\d+|sr\d+|fd\d+|mmcblk\d+boot\d+|mmcblk\d+rpmb)$`)
)

// isPhysicalDisk decide si un nombre de dispositivo de lsblk es un disco
// físico gestionable (true) o ruido del sistema (false).
func isPhysicalDisk(name string) bool {
	if excludedDiskRe.MatchString(name) {
		return false
	}
	return physDiskRe.MatchString(name)
}

// kindFromName clasifica por el nombre del dispositivo: solo NVMe se puede
// deducir sin preguntar al disco.
func kindFromName(name string) string {
	if strings.HasPrefix(name, "nvme") {
		return "nvme"
	}
	return ""
}

// kindFromRotational usa el flag rotational del kernel (/sys/block/<dev>/
// queue/rotational) cuando SMART no reporta el régimen de giro: 1 = HDD,
// 0 = SSD. Devuelve "" si no hay dato.
func kindFromRotational(name string) string {
	b, err := os.ReadFile("/sys/block/" + name + "/queue/rotational")
	if err != nil {
		return ""
	}
	switch strings.TrimSpace(string(b)) {
	case "1":
		return "hdd"
	case "0":
		return "ssd"
	}
	return ""
}

const (
	smartInterval   = 10 * time.Minute
	smartMaxBackoff = 30 * time.Minute
)

// SmartCollector — caché de discos con estado SMART.
type SmartCollector struct {
	db      *sql.DB
	h       *hub.Hub
	al      *alerts.Alerter
	sensors *SensorsCollector

	mu         sync.RWMutex
	disks      []model.Disk
	fails      int
	stale      bool
	lastSeries map[string]time.Time
	// prevSmart recuerda el último estado publicado por disco para emitir
	// disk.smart solo en cambios (las pestañas abiertas se actualizan por
	// SSE; sin esto una pestaña vieja mostraba SMART obsoleto hasta recargar).
	prevSmart map[string]string
	// prevCRC recuerda el UDMA CRC de la pasada anterior, indexado por serial
	// cuando el serial identifica a un solo disco y por nombre de dispositivo
	// cuando no (ver applyCrcDeltas). El delta es lo accionable: el acumulado
	// de por vida no se resetea y persigue al disco equivocado tras un cambio
	// de bahías (caso real bigtank 4-Ago-2026).
	prevCRC map[string]int64
}

// NewSmartCollector crea el colector SMART.
func NewSmartCollector(d *sql.DB, h *hub.Hub, al *alerts.Alerter, sensors *SensorsCollector) *SmartCollector {
	return &SmartCollector{
		db:         d,
		h:          h,
		al:         al,
		sensors:    sensors,
		lastSeries: map[string]time.Time{},
		prevSmart:  map[string]string{},
		prevCRC:    map[string]int64{},
	}
}

// Name implementa Collector.
func (c *SmartCollector) Name() string { return "smart" }

// Run — bucle con ticker y backoff (patrón del skill).
func (c *SmartCollector) Run(ctx context.Context) {
	interval := smartInterval
	t := time.NewTicker(interval)
	defer t.Stop()
	if err := c.collectOnce(ctx); err != nil {
		log.Printf("smart: %v", err)
		c.fails++
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := c.collectOnce(ctx); err != nil {
				log.Printf("smart: %v", err)
				c.fails++
			} else {
				c.fails = 0
			}
			if c.fails >= 3 {
				if !c.stale {
					log.Printf("smart: fuente stale tras %d fallos; backoff", c.fails)
				}
				c.stale = true
				interval = min(2*interval, smartMaxBackoff)
				t.Reset(interval)
			} else if interval != smartInterval {
				c.stale = false
				interval = smartInterval
				t.Reset(interval)
			}
		}
	}
}

// Disks — caché de discos (copia defensiva).
func (c *SmartCollector) Disks() []model.Disk {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.Disk, len(c.disks))
	copy(out, c.disks)
	return out
}

// lsblkJSON — salida de 'lsblk -J -b -o NAME,MODEL,SERIAL,SIZE,TYPE'.
type lsblkJSON struct {
	BlockDevices []struct {
		Name   string `json:"name"`
		Model  string `json:"model"`
		Serial string `json:"serial"`
		Size   uint64 `json:"size"`
		Type   string `json:"type"`
	} `json:"blockdevices"`
}

// smartJSON — subconjunto tolerante de 'smartctl -j -a'.
type smartJSON struct {
	ModelName    string `json:"model_name"`
	ModelFamily  string `json:"model_family"`
	SerialNumber string `json:"serial_number"`
	Temperature  struct {
		Current float64 `json:"current"`
	} `json:"temperature"`
	SmartStatus *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	// RotationRate: 0 en SSD, rpm en HDD, ausente cuando smartctl no lo sabe.
	// Es la fuente preferente para clasificar el disco (issue #166).
	RotationRate *int `json:"rotation_rate"`
	PowerOnTime  struct {
		Hours uint64 `json:"hours"`
	} `json:"power_on_time"`
	UserCapacity struct {
		Bytes uint64 `json:"bytes"`
	} `json:"user_capacity"`
	NVMeSmartHealthLog *struct {
		Temperature       float64 `json:"temperature"`
		AvailableSparePct float64 `json:"available_spare"`
		CriticalWarning   int     `json:"critical_warning"`
	} `json:"nvme_smart_health_information_log"`
	AtaAttrs *struct {
		Table []struct {
			Name string `json:"name"`
			Raw  struct {
				Value int64  `json:"value"`
				Str   string `json:"string"`
			} `json:"raw"`
			ID         int    `json:"id"`
			Value      int64  `json:"value"`
			Worst      int64  `json:"worst"`
			Thresh     int64  `json:"thresh"`
			WhenFailed string `json:"when_failed"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	// Selftest log (ATA) y error log (ATA) — U1: drill-down SMART.
	//
	// Los nombres de sección y de campo salen de smartmontools 7.5
	// (ataprint.cpp / nvmeprint.cpp) y están verificados contra un
	// 'smartctl -j -a' real de SATA y de NVMe. Ojo con los parecidos:
	// 'ata_smart_selective_self_test_log' es OTRO log (el selectivo) y
	// 'ata_smart_data.self_test.status' es el estado del test en curso, no
	// el historial.
	AtaSelftestLog *struct {
		Standard *struct {
			Table []struct {
				Type struct {
					String string `json:"string"`
				} `json:"type"`
				Status struct {
					String string `json:"string"`
					// Solo presente mientras el test corre, y es lo que
					// FALTA por hacer: 40 = va por el 60%
					// (ataprint.cpp: (test_status & 0x0f) * 10).
					RemainingPct int `json:"remaining_percent"`
				} `json:"status"`
				LifetimeHours int64 `json:"lifetime_hours"`
			} `json:"table"`
		} `json:"standard"`
	} `json:"ata_smart_self_test_log"`
	AtaErrorLog *struct {
		Summary *struct {
			// Count = errores de por vida del disco; la tabla trae solo
			// los últimos 5 (ataprint.cpp: logged_count).
			Count int `json:"count"`
			Table []struct {
				Number        int    `json:"error_number"`
				LifetimeHours int64  `json:"lifetime_hours"`
				Description   string `json:"error_description"`
			} `json:"table"`
		} `json:"summary"`
	} `json:"ata_smart_error_log"`
	// NVMe self-test: la tabla son resultados ya terminados y NO llevan
	// porcentaje por entrada (el del test en curso cuelga del log, no de la
	// tabla), así que Percent se queda sin fijar y la UI pinta "—".
	NVMeSelfTest *struct {
		Table []struct {
			Code struct {
				String string `json:"string"`
			} `json:"self_test_code"`
			Result struct {
				String string `json:"string"`
			} `json:"self_test_result"`
			PowerOnHours int64 `json:"power_on_hours"`
		} `json:"table"`
	} `json:"nvme_self_test_log"`
}

// collectOnce — inventario lsblk y SMART por disco (un fallo de un disco no
// falla la pasada; solo falla si el inventario no se puede leer).
func (c *SmartCollector) collectOnce(ctx context.Context) error {
	out, err := executil.Run(ctx, 10*time.Second, "lsblk", "-J", "-b",
		"-o", "NAME,MODEL,SERIAL,SIZE,TYPE")
	if err != nil {
		return err
	}
	var inv lsblkJSON
	if err := json.Unmarshal(out, &inv); err != nil {
		return fmt.Errorf("lsblk JSON: %w", err)
	}
	disks := []model.Disk{}
	// Enlaces estables by-id (una pasada por colecta, no por disco).
	byIDs := byIDMap("/dev/disk/by-id")
	for _, bd := range inv.BlockDevices {
		if bd.Type != "disk" || !isPhysicalDisk(bd.Name) {
			continue
		}
		d := model.Disk{
			Dev:       bd.Name,
			Model:     strings.TrimSpace(bd.Model),
			Serial:    bd.Serial,
			SizeBytes: bd.Size,
			ByID:      byIDs[bd.Name],
			Kind:      kindFromName(bd.Name),
			// Por defecto "unknown": eMMC / USB sin SAT no hablan smartctl
			// y no deben aparecer como error ni como "ok".
			Smart:       "unknown",
			SmartDetail: "no disponible",
		}
		c.fillSmart(ctx, &d)
		// Si smartctl no dio el régimen de giro, el flag rotational del kernel
		// sigue valiendo (0 = SSD, 1 = HDD). Sin dato queda "" y los umbrales
		// lo tratan como HDD.
		if d.Kind == "" {
			d.Kind = kindFromRotational(bd.Name)
		}
		if t, ok := c.sensors.Temp(bd.Name); ok && t > 0 {
			d.TempC = &t // sensores (30 s) tienen preferencia sobre smartctl (10 min)
		}
		disks = append(disks, d)
	}
	c.applyCrcDeltas(disks)
	c.mu.Lock()
	c.disks = disks
	c.mu.Unlock()
	c.al.EvaluateDisks(ctx, disks)
	c.publishSmartChanges(disks)
	c.persistSeries(ctx, disks)
	return nil
}

// publishSmartChanges emite disk.smart por SSE cuando cambia el estado o el
// detalle SMART de un disco (p. ej. un disco pasa a warn entre dos pasadas
// de 10 min). La primera pasada solo siembra el mapa (sin tormenta de
// eventos al arrancar; las pestañas nuevas ya traen el dato fresco del GET).
func (c *SmartCollector) publishSmartChanges(disks []model.Disk) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := map[string]bool{}
	for _, d := range disks {
		seen[d.Dev] = true
		key := d.Smart + "|" + d.SmartDetail
		prev, ok := c.prevSmart[d.Dev]
		c.prevSmart[d.Dev] = key
		if !ok || prev == key {
			continue
		}
		c.h.Publish("disk.smart", map[string]any{
			"dev":             d.Dev,
			"smart":           d.Smart,
			"smart_detail":    d.SmartDetail,
			"realloc_sectors": d.ReallocSectors,
			"pending_sectors": d.PendingSectors,
			"offline_uncorr":  d.OfflineUncorr,
			"crc_errors":      d.CrcErrors,
			"crc_recent":      d.CrcRecent,
			"nvme_warn":       d.NvmeWarn,
		})
	}
	// Podar discos que ya no existen (extraídos) para no filtrar memoria.
	for dev := range c.prevSmart {
		if !seen[dev] {
			delete(c.prevSmart, dev)
		}
	}
}

// fillSmart rellena estado SMART de un disco; tolerante ante fallos.
func (c *SmartCollector) fillSmart(ctx context.Context, d *model.Disk) {
	// RunTolerant: smartctl devuelve !=0 como bitfield de avisos (p. ej.
	// self-test log con errores en un disco muriendo) pero su JSON es válido.
	out, err := executil.RunTolerant(ctx, 60*time.Second, "smartctl", "-j", "-a", "/dev/"+d.Dev)
	if err != nil && len(out) == 0 {
		d.SmartDetail = "smartctl no disponible"
		return
	}
	if err := parseSmartJSON(out, d); err != nil {
		d.SmartDetail = "salida smartctl no parseable"
		return
	}
}

// parseSmartJSON aplica la salida JSON de 'smartctl -j -a' sobre d.
// Función pura (testeable con fixtures reales).
func parseSmartJSON(out []byte, d *model.Disk) error {
	var sj smartJSON
	if err := json.Unmarshal(out, &sj); err != nil {
		return err
	}
	if sj.ModelName != "" {
		d.Model = sj.ModelName
	}
	if sj.SerialNumber != "" {
		d.Serial = sj.SerialNumber
	}
	// El régimen de giro manda sobre el resto de pistas (0 = SSD). NVMe no se
	// toca: su nombre ya lo identifica y smartctl no siempre reporta la tasa.
	if sj.RotationRate != nil && d.Kind != "nvme" {
		if *sj.RotationRate > 0 {
			d.Kind = "hdd"
		} else {
			d.Kind = "ssd"
		}
	}
	if sj.Temperature.Current > 0 {
		t := sj.Temperature.Current
		d.TempC = &t
	}
	if sj.PowerOnTime.Hours > 0 {
		d.Hours = sj.PowerOnTime.Hours
	}
	if sj.UserCapacity.Bytes > 0 {
		d.SizeBytes = sj.UserCapacity.Bytes
	}
	if sj.SmartStatus == nil {
		// Sin sección smart_status (eMMC, USB sin SAT: smartctl emite JSON de
		// error "Unable to detect device type" con exit != 0): no es un FALLO
		// del disco, es que el dispositivo no habla SMART.
		d.Smart = "unknown"
		d.SmartDetail = "no disponible"
	} else {
		d.Smart = "ok"
		d.SmartDetail = "PASSED"
		if !sj.SmartStatus.Passed {
			d.Smart = "crit"
			d.SmartDetail = "FAILED"
		}
	}
	// Avisos ATA: sectores reasignados, pendientes, incorregibles offline
	// y errores CRC de link SATA (firma de cable/puerto, no del disco).
	if sj.AtaAttrs != nil {
		var realloc, pending, offunc, crc int64
		for _, a := range sj.AtaAttrs.Table {
			switch a.Name {
			case "Reallocated_Sector_Ct":
				realloc = a.Raw.Value
			case "Current_Pending_Sector":
				pending = a.Raw.Value
			case "Offline_Uncorrectable":
				offunc = a.Raw.Value
			case "UDMA_CRC_Error_Count":
				crc = a.Raw.Value
			}
		}
		d.ReallocSectors = realloc
		d.PendingSectors = pending
		d.OfflineUncorr = offunc
		d.CrcErrors = crc
		if realloc > 0 || pending > 0 || offunc > 0 {
			if d.Smart == "ok" {
				d.Smart = "warn"
			}
			d.SmartDetail = fmt.Sprintf("%s (realloc=%d pending=%d offunc=%d)", d.SmartDetail, realloc, pending, offunc)
		}
		// CRC aislado NO eleva a warn aquí: es contador de por vida (no se
		// resetea) y lo accionable es su crecimiento — lo evalúa
		// applyCrcDelta en collectOnce con el valor de la pasada anterior.
	}
	// NVMe: temperatura y avisos críticos viven en otro log.
	if sj.NVMeSmartHealthLog != nil {
		if sj.NVMeSmartHealthLog.Temperature > 0 {
			t := sj.NVMeSmartHealthLog.Temperature
			d.TempC = &t
		}
		if sj.NVMeSmartHealthLog.CriticalWarning > 0 {
			if d.Smart == "ok" {
				d.Smart = "warn"
			}
			d.NvmeWarn = sj.NVMeSmartHealthLog.CriticalWarning
			d.SmartDetail = fmt.Sprintf("%s (nvme warning=%d)", d.SmartDetail, sj.NVMeSmartHealthLog.CriticalWarning)
		}
	}
	// Detalle completo (U1): atributos, selftests y error log del mismo JSON.
	// Solo se construye si hay algo que mostrar (ATA o NVMe).
	d.SmartFull = buildSmartDetail(sj)
	return nil
}

// buildSmartDetail — construye el detalle completo (atributos + selftests +
// error log) a partir del JSON de smartctl. Función pura (testeable).
func buildSmartDetail(sj smartJSON) *model.DiskSmartDetail {
	det := &model.DiskSmartDetail{}
	if sj.AtaAttrs != nil {
		det.Protocol = "ata"
		for _, a := range sj.AtaAttrs.Table {
			det.Attributes = append(det.Attributes, model.SmartAttr{
				ID: a.ID, Name: a.Name, Value: a.Value, Worst: a.Worst,
				Thresh: a.Thresh, Raw: a.Raw.Str, WhenFailed: a.WhenFailed,
			})
		}
		if sj.AtaSelftestLog != nil && sj.AtaSelftestLog.Standard != nil {
			for _, s := range sj.AtaSelftestLog.Standard.Table {
				// smartctl da lo que QUEDA; la UI muestra lo hecho. Sin
				// campo, el test ya terminó: 0 restante = 100 % hecho.
				done := 100 - s.Status.RemainingPct
				det.Selftests = append(det.Selftests, model.SmartSelftest{
					Type: s.Type.String, Status: s.Status.String,
					LifetimeHours: s.LifetimeHours, Percent: &done,
				})
			}
		}
		if sj.AtaErrorLog != nil && sj.AtaErrorLog.Summary != nil {
			det.ErrorLog.Count = sj.AtaErrorLog.Summary.Count
			for _, e := range sj.AtaErrorLog.Summary.Table {
				det.ErrorLog.Entries = append(det.ErrorLog.Entries, model.SmartErrorEntry{
					Number: e.Number, LifetimeHours: e.LifetimeHours, Detail: e.Description,
				})
			}
		}
	} else if sj.NVMeSmartHealthLog != nil || sj.NVMeSelfTest != nil {
		det.Protocol = "nvme"
		if sj.NVMeSmartHealthLog != nil {
			det.Attributes = append(det.Attributes,
				model.SmartAttr{Name: "temperature", Value: int64(sj.NVMeSmartHealthLog.Temperature), Raw: fmt.Sprintf("%.0f", sj.NVMeSmartHealthLog.Temperature), WhenFailed: "-"},
				model.SmartAttr{Name: "available_spare", Value: int64(sj.NVMeSmartHealthLog.AvailableSparePct), Raw: fmt.Sprintf("%.0f%%", sj.NVMeSmartHealthLog.AvailableSparePct), WhenFailed: "-"},
				model.SmartAttr{Name: "critical_warning", Value: int64(sj.NVMeSmartHealthLog.CriticalWarning), Raw: fmt.Sprintf("%d", sj.NVMeSmartHealthLog.CriticalWarning), WhenFailed: "-"},
			)
		}
		if sj.NVMeSelfTest != nil {
			for _, s := range sj.NVMeSelfTest.Table {
				det.Selftests = append(det.Selftests, model.SmartSelftest{
					Type: s.Code.String, Status: s.Result.String,
					LifetimeHours: s.PowerOnHours,
				})
			}
		}
	}
	if len(det.Attributes) == 0 && len(det.Selftests) == 0 && det.ErrorLog.Count == 0 {
		return nil // sin detalle que ofrecer (p. ej. disco sin SMART)
	}
	return det
}

// crcHistoryWarn — acumulado de por vida a partir del cual el CRC se menciona
// como contexto ("histórico, estable") aunque no esté creciendo.
const crcHistoryWarn = 100

// applyCrcDelta calcula el crecimiento de UDMA CRC desde la pasada anterior
// (prev/ok = valor previo) y ajusta estado/detalle. Lo que importa es el
// CRECIMIENTO (link roto AHORA): el acumulado de por vida no se resetea y
// perseguiría al disco equivocado tras un cambio de bahías (caso real
// bigtank 4-Ago-2026: disco absuelto marcado "cable malo" por su histórico
// mientras el puerto roto azotaba a otro disco).
// applyCrcDeltas calcula el crecimiento de CRC de toda la colecta y refresca
// prevCRC, podando lo que ya no está.
//
// Va DESPUÉS del inventario, no dentro, porque la clave depende de los
// seriales de la pasada entera: un serial que comparten dos discos no
// identifica a ninguno y los dos tienen que caer al nombre de dispositivo.
// Decidirlo sobre la marcha le daría la clave de serial al primero y el
// respaldo al segundo, o sea un resultado que depende del orden de
// enumeración. Los puentes USB-SATA genéricos reparten el mismo serial entre
// unidades (citadel-01 tiene uno, "000000002907"), y las imágenes de VM
// clonadas, también: con la clave compartida el disco que se degradaba salía
// "ok" y su vecino sano se quedaba en "warn" para siempre (#250).
//
// Las claves llevan prefijo para que un serial que se parezca a un nombre de
// dispositivo no pueda colisionar con el respaldo. prevCRC es memoria
// volátil, así que cambiar el formato cuesta una pasada sin delta.
func (c *SmartCollector) applyCrcDeltas(disks []model.Disk) {
	shared := map[string]int{}
	for _, d := range disks {
		if d.Serial != "" {
			shared[d.Serial]++
		}
	}
	seen := make(map[string]bool, len(disks))
	for i := range disks {
		// El serial sobrevive a un cambio de bahía (el sdX no), así que se
		// prefiere mientras identifique a un solo disco.
		key := "dev:" + disks[i].Dev
		if s := disks[i].Serial; s != "" && shared[s] == 1 {
			key = "serial:" + s
		}
		prev, ok := c.prevCRC[key]
		applyCrcDelta(&disks[i], prev, ok)
		// El contador es de por vida y no baja: una lectura menor es una
		// pasada en la que smartctl falló (CrcErrors queda a 0). Guardarla
		// convertía el histórico entero en "+N nuevos" a la siguiente (#464).
		if !ok || disks[i].CrcErrors >= prev {
			c.prevCRC[key] = disks[i].CrcErrors
		}
		seen[key] = true
	}
	// Podar discos retirados.
	for key := range c.prevCRC {
		if !seen[key] {
			delete(c.prevCRC, key)
		}
	}
}

func applyCrcDelta(d *model.Disk, prev int64, ok bool) {
	d.CrcRecent = 0
	if ok && d.CrcErrors > prev {
		d.CrcRecent = d.CrcErrors - prev
	}
	switch {
	case d.CrcRecent > 0:
		if d.Smart == "ok" {
			d.Smart = "warn"
		}
		d.SmartDetail = fmt.Sprintf("%s (crc=%d, +%d nuevos)", d.SmartDetail, d.CrcErrors, d.CrcRecent)
	case d.CrcErrors >= crcHistoryWarn:
		// Histórico estable: contexto, no alarma (el estado no cambia).
		d.SmartDetail = fmt.Sprintf("%s (crc=%d histórico, estable)", d.SmartDetail, d.CrcErrors)
	}
}

// persistSeries guarda disk.<dev>.temp cada seriesInterval (con retención).
func (c *SmartCollector) persistSeries(ctx context.Context, disks []model.Disk) {
	now := time.Now()
	for _, d := range disks {
		if d.TempC == nil || *d.TempC <= 0 {
			continue
		}
		key := "disk." + d.Dev + ".temp"
		if last, ok := c.lastSeries[key]; ok && now.Sub(last) < seriesInterval {
			continue
		}
		if _, err := c.db.ExecContext(ctx,
			"INSERT INTO series(source, ts, value) VALUES (?,?,?)",
			key, now.UTC().Format(time.RFC3339), *d.TempC); err != nil {
			log.Printf("smart series: %v", err)
			continue
		}
		c.lastSeries[key] = now
	}
}
