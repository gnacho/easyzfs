// sensors.go — temperaturas desde /sys/class/hwmon (drivetemp, nvme).
// Intervalo 30 s. Publica disk.temp solo cuando cambia ≥1 °C.
package collectors

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

const sensorsInterval = 30 * time.Second

// SensorsCollector — mapa dev → °C leído de hwmon.
type SensorsCollector struct {
	h *hub.Hub

	mu      sync.RWMutex
	temps   map[string]float64
	lastPub map[string]int // última temp publicada (enteros, para dedupe)
	fails   int
}

// NewSensorsCollector crea el colector de sensores.
func NewSensorsCollector(h *hub.Hub) *SensorsCollector {
	return &SensorsCollector{
		h:       h,
		temps:   map[string]float64{},
		lastPub: map[string]int{},
	}
}

// Name implementa Collector.
func (c *SensorsCollector) Name() string { return "sensors" }

// Run — bucle con ticker; un fallo de lectura degrada, no tumba.
func (c *SensorsCollector) Run(ctx context.Context) {
	t := time.NewTicker(sensorsInterval)
	defer t.Stop()
	c.collectOnce()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.collectOnce()
		}
	}
}

// Temp devuelve la temperatura conocida de un dev, aceptando el nombre de una
// partición ('sdb1') cuando el sensor es el del disco entero ('sdb').
//
// Antes caía a una coincidencia por PREFIJO en los dos sentidos, que pasado
// sdz devolvía la temperatura de otro disco: HasPrefix("sdaa", "sda") es
// cierto, así que un disco sin sensor propio heredaba el de su vecino, pisaba
// la lectura correcta de smartctl y alimentaba la alerta disk_temp con el
// número equivocado (#248). Un JBOD con más de 26 discos es justo el hardware
// de esta aplicación.
func (c *SensorsCollector) Temp(dev string) (float64, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if t, ok := c.temps[dev]; ok {
		return t, true
	}
	if base := model.StripPart(dev); base != dev {
		if t, ok := c.temps[base]; ok {
			return t, true
		}
	}
	return 0, false
}

// collectOnce recorre /sys/class/hwmon buscando sensores de disco.
func (c *SensorsCollector) collectOnce() {
	entries, err := os.ReadDir("/sys/class/hwmon")
	if err != nil {
		c.fails++
		if c.fails == 3 {
			log.Printf("sensors: /sys/class/hwmon: %v (fuente stale)", err)
		}
		return
	}
	c.fails = 0
	temps := map[string]float64{}
	for _, e := range entries {
		dir := filepath.Join("/sys/class/hwmon", e.Name())
		nameRaw, err := os.ReadFile(filepath.Join(dir, "name"))
		if err != nil {
			continue
		}
		name := strings.TrimSpace(string(nameRaw))
		if name != "drivetemp" && name != "nvme" {
			continue
		}
		devs := hwmonDevices(dir)
		if len(devs) == 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, "temp1_input"))
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
		if err != nil {
			continue
		}
		for _, dev := range devs {
			temps[dev] = milli / 1000
		}
	}
	c.mu.Lock()
	c.temps = temps
	c.mu.Unlock()
	c.publish(temps)
}

// nvmeNsRe — namespace NVMe ('nvme0n1'). Deja fuera el char genérico
// ('ng0n1') y las rutas de multipath ('nvme0c0n1'), que no son discos.
var nvmeNsRe = regexp.MustCompile(`^nvme\d+n\d+$`)

// hwmonDevices — dispositivos de bloque asociados a un hwmon.
//
// Ningún driver de los dos que interesan registra el hwmon contra el propio
// bloque, así que el nombre NO sale del enlace 'device', hay que bajar a
// buscarlo:
//
//   - drivetemp lo registra contra el dispositivo SCSI (drivetemp.c:
//     'hwmon_device_register_with_info(dev->parent, …)', con dev->parent =
//     sdev->sdev_gendev), cuya ruta es '…/target2:0:0/2:0:0:0' y que lleva el
//     bloque en 'device/block/sda'.
//   - nvme lo registra contra el CONTROLADOR ('…/nvme/nvme0'), y los
//     namespaces son subdirectorios suyos. Un controlador con varios
//     namespaces expone UNA temperatura compuesta del aparato entero, así que
//     todos ellos comparten legítimamente el mismo sensor.
//
// Devuelve lista porque ese caso NVMe es uno a varios.
func hwmonDevices(dir string) []string {
	devDir := filepath.Join(dir, "device")
	// SCSI/ATA: el bloque cuelga del dispositivo.
	if ents, err := os.ReadDir(filepath.Join(devDir, "block")); err == nil && len(ents) > 0 {
		out := make([]string, 0, len(ents))
		for _, e := range ents {
			out = append(out, e.Name())
		}
		return out
	}
	// NVMe: namespaces del controlador.
	if ents, err := os.ReadDir(devDir); err == nil {
		out := []string{}
		for _, e := range ents {
			if nvmeNsRe.MatchString(e.Name()) {
				out = append(out, e.Name())
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	// Último recurso: que el propio enlace nombre ya un bloque.
	if dev := hwmonDeviceFromLink(dir); dev != "" {
		return []string{dev}
	}
	return nil
}

// hwmonDeviceFromLink — nombre de bloque leído del texto del enlace 'device'.
func hwmonDeviceFromLink(dir string) string {
	link, err := os.Readlink(filepath.Join(dir, "device"))
	if err != nil {
		return ""
	}
	parts := strings.Split(filepath.Clean(link), "/")
	for i := len(parts) - 1; i >= 0; i-- {
		p := parts[i]
		if p == "block" && i+1 < len(parts) {
			return parts[i+1]
		}
		if strings.HasPrefix(p, "sd") || strings.HasPrefix(p, "hd") || strings.HasPrefix(p, "vd") {
			return p
		}
		// nvme: solo namespaces ('nvme0n1'), no controladores ('nvme0')
		if nvmeNsRe.MatchString(p) {
			return p
		}
	}
	return ""
}

// publish emite disk.temp cuando cambia el valor entero.
func (c *SensorsCollector) publish(temps map[string]float64) {
	for dev, t := range temps {
		ti := int(t)
		if last, ok := c.lastPub[dev]; !ok || last != ti {
			c.h.Publish("disk.temp", map[string]any{"dev": dev, "temp_c": t})
			c.lastPub[dev] = ti
		}
	}
}
