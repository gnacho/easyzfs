package collectors

import (
	"os"
	"strings"
	"testing"

	"easyzfs/internal/model"
)

// Caso real reportado: la lista cruda de lsblk incluía zd0 (zvol) y
// mmcblk0boot0/boot1 (particiones hardware eMMC), que no deben mostrarse.
func TestIsPhysicalDisk(t *testing.T) {
	yes := []string{
		"sda", "sdaa", "hdb", "vda", "xvdc",
		"nvme0n1", "nvme1n1", "nvme2n1", "nvme3n1",
		"mmcblk0", "mmcblk1",
	}
	no := []string{
		"zd0", "zd16", // zvols ZFS
		"loop0", "loop7", "ram0", "dm-0", "dm-1", "sr0", "fd0",
		"mmcblk0boot0", "mmcblk0boot1", "mmcblk0rpmb", // particiones hardware eMMC
		"sda1", "nvme0n1p1", "mmcblk0p1", // particiones (lsblk type=part, doble seguro)
		"", "md0", "nbd0", "zram0",
	}
	for _, n := range yes {
		if !isPhysicalDisk(n) {
			t.Errorf("%s debería ser disco físico", n)
		}
	}
	for _, n := range no {
		if isPhysicalDisk(n) {
			t.Errorf("%s NO debería ser disco físico", n)
		}
	}
}

// Regresión del bug "disco muriendo aparece como SMART no disponible":
// smartctl sale con exit 192 (self-test log con errores) pero emite JSON
// válido; antes se descartaba la salida y el disco quedaba "unknown".
// Fixture = salida real de /dev/sdb (TEST0001, 2528 realloc + 184 pending)
// de un host de producción (anonimizado).
func TestParseSmartJSON_DiscoMuriendoExit192(t *testing.T) {
	out, err := os.ReadFile("testdata/smart_sdb_exit192.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	d := model.Disk{Dev: "sdb", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.Smart != "warn" {
		t.Errorf("Smart = %q, esperado warn", d.Smart)
	}
	if d.ReallocSectors != 2528 || d.PendingSectors != 184 || d.OfflineUncorr != 184 {
		t.Errorf("contadores = realloc:%d pending:%d offunc:%d, esperados 2528/184/184",
			d.ReallocSectors, d.PendingSectors, d.OfflineUncorr)
	}
	if d.Hours == 0 {
		t.Errorf("horas de uso no parseadas")
	}
	// El drill-down, sobre la MISMA captura. Este fixture trae 20 entradas
	// de self-test y 46 errores de por vida; durante meses el parser leyó
	// las tres secciones con claves que smartctl no emite y devolvía 0/0/0,
	// y este test pasaba porque solo miraba los contadores de arriba. La UI
	// pintaba "Sin errores registrados" para un disco que se está muriendo.
	if d.SmartFull == nil {
		t.Fatal("SmartFull nil para un disco con logs")
	}
	if len(d.SmartFull.Selftests) != 20 {
		t.Errorf("len(Selftests) = %d, el fixture trae 20 entradas", len(d.SmartFull.Selftests))
	}
	if d.SmartFull.ErrorLog.Count != 46 {
		t.Errorf("ErrorLog.Count = %d, el fixture dice 46 errores de por vida", d.SmartFull.ErrorLog.Count)
	}
	if len(d.SmartFull.ErrorLog.Entries) == 0 {
		t.Fatal("ErrorLog.Entries vacío: el fixture trae la tabla de los últimos errores")
	}
	if e := d.SmartFull.ErrorLog.Entries[0]; e.Number == 0 || e.LifetimeHours == 0 || e.Detail == "" {
		t.Errorf("error[0] = %+v: falta número, horas o descripción", e)
	}
	if st := d.SmartFull.Selftests[0]; st.Type == "" || st.Status == "" {
		t.Errorf("selftest[0] = %+v: falta tipo o resultado", st)
	}
}

// Tormenta de link SATA (caso real sdc TEST0002: >1,1M UDMA CRC): el parser
// rellena CrcErrors pero NO decide por el acumulado (es de por vida y no se
// resetea); el warn llega por los realloc=48. El juicio del CRC es del delta
// (applyCrcDelta, testeado aparte).
func TestParseSmartJSON_TormentaCRC(t *testing.T) {
	out := []byte(`{
		"model_name": "ST12000NM0127", "serial_number": "TEST0002",
		"smart_status": {"passed": true},
		"power_on_time": {"hours": 9194},
		"ata_smart_attributes": {"table": [
			{"name": "Reallocated_Sector_Ct", "raw": {"value": 48}},
			{"name": "Current_Pending_Sector", "raw": {"value": 0}},
			{"name": "Offline_Uncorrectable", "raw": {"value": 0}},
			{"name": "UDMA_CRC_Error_Count", "raw": {"value": 1184752}}
		]}
	}`)
	d := model.Disk{Dev: "sdc", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.Smart != "warn" {
		t.Errorf("Smart = %q, esperado warn (por realloc=48)", d.Smart)
	}
	if d.CrcErrors != 1184752 {
		t.Errorf("CrcErrors = %d, esperado 1184752", d.CrcErrors)
	}
	if strings.Contains(d.SmartDetail, "crc=") {
		t.Errorf("SmartDetail %q no debe juzgar el CRC absoluto (eso es el delta)", d.SmartDetail)
	}
}

// applyCrcDelta — la regla del 4-Ago-2026: lo accionable es el CRECIMIENTO.
// Tormenta activa → warn + "+N nuevos"; histórico alto congelado → contexto
// "estable" sin elevar warn; primera pasada (sin previo) → delta 0.
func TestApplyCrcDelta(t *testing.T) {
	casos := []struct {
		nombre     string
		crc, prev  int64
		ok         bool
		smart      string
		wantSmart  string
		wantRecent int64
		wantDetail string
	}{
		{"tormenta activa", 417, 284, true, "ok", "warn", 133, "+133 nuevos"},
		{"histórico congelado", 1196981, 1196981, true, "ok", "ok", 0, "histórico, estable"},
		{"primera pasada", 417, 0, false, "ok", "ok", 0, "histórico, estable"},
		{"sano", 2, 2, true, "ok", "ok", 0, "PASSED"},
		{"contador no crece", 500, 600, true, "ok", "ok", 0, "histórico, estable"},
	}
	for _, c := range casos {
		d := model.Disk{Dev: "sdx", Smart: c.smart, SmartDetail: "PASSED", CrcErrors: c.crc}
		applyCrcDelta(&d, c.prev, c.ok)
		if d.Smart != c.wantSmart {
			t.Errorf("%s: Smart = %q, esperado %q", c.nombre, d.Smart, c.wantSmart)
		}
		if d.CrcRecent != c.wantRecent {
			t.Errorf("%s: CrcRecent = %d, esperado %d", c.nombre, d.CrcRecent, c.wantRecent)
		}
		if !strings.Contains(d.SmartDetail, c.wantDetail) {
			t.Errorf("%s: SmartDetail %q sin %q", c.nombre, d.SmartDetail, c.wantDetail)
		}
	}
}

// Dispositivo sin SMART (eMMC sin SAT de un host real): smartctl emite JSON de error
// sin sección smart_status. Debe quedar "unknown", NO "crit" (regresión del
// parseo tolerante: smart_status ausente se deserializaba como passed=false).
func TestParseSmartJSON_SinSmart(t *testing.T) {
	out, err := os.ReadFile("testdata/smart_mmcblk0_nosmart.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	d := model.Disk{Dev: "mmcblk0", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.Smart != "unknown" {
		t.Errorf("Smart = %q, esperado unknown", d.Smart)
	}
	if d.SmartDetail != "no disponible" {
		t.Errorf("SmartDetail = %q, esperado 'no disponible'", d.SmartDetail)
	}
}

// Disco sano con un CRC histórico suelto: no debe avisar por CRC.
func TestParseSmartJSON_SanoConCRCHistorico(t *testing.T) {
	out := []byte(`{
		"model_name": "ST12000NM0127", "serial_number": "TEST0004",
		"smart_status": {"passed": true},
		"power_on_time": {"hours": 9519},
		"ata_smart_attributes": {"table": [
			{"name": "Reallocated_Sector_Ct", "raw": {"value": 0}},
			{"name": "Current_Pending_Sector", "raw": {"value": 0}},
			{"name": "Offline_Uncorrectable", "raw": {"value": 0}},
			{"name": "UDMA_CRC_Error_Count", "raw": {"value": 3}}
		]}
	}`)
	d := model.Disk{Dev: "sdd", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.Smart != "ok" {
		t.Errorf("Smart = %q, esperado ok", d.Smart)
	}
}

// U1 — detalle SMART completo desde un fixture ATA real (atributos con
// id/value/worst/thresh/when_failed + selftest log + error log).
func TestParseSmartDetail_ATA(t *testing.T) {
	out := []byte(`{
		"model_name": "ST12000NM0127", "serial_number": "TEST0005",
		"smart_status": {"passed": true},
		"power_on_time": {"hours": 9519},
		"ata_smart_attributes": {"table": [
			{"id": 1, "name": "Raw_Read_Error_Rate", "value": 100, "worst": 16, "thresh": 6, "raw": {"value": 0, "string": "0"}, "when_failed": "-"},
			{"id": 5, "name": "Reallocated_Sector_Ct", "value": 100, "worst": 100, "thresh": 36, "raw": {"value": 48, "string": "48"}, "when_failed": "-"},
			{"id": 197, "name": "Current_Pending_Sector", "value": 99, "worst": 99, "thresh": 0, "raw": {"value": 4, "string": "4"}, "when_failed": "Past"}
		]},
		"ata_smart_self_test_log": {"standard": {"revision": 1, "table": [
			{"type": {"value": 1, "string": "Short offline"}, "status": {"value": 0, "string": "Completed without error", "passed": true}, "lifetime_hours": 9519},
			{"type": {"value": 2, "string": "Extended offline"}, "status": {"value": 249, "string": "Self-test routine in progress", "remaining_percent": 90}, "lifetime_hours": 9500}
		]}},
		"ata_smart_error_log": {"summary": {"revision": 1, "count": 614, "logged_count": 2, "table": [
			{"error_number": 614, "lifetime_hours": 10643, "completion_registers": {"error": 64, "status": 83, "lba": 16777215}, "error_description": "Error: UNC at LBA = 0x0fffffff = 268435455"},
			{"error_number": 613, "lifetime_hours": 10640, "completion_registers": {"error": 4, "status": 81, "lba": 0}, "error_description": "Error: ABRT at LBA = 0x00000000 = 0"}
		]}}
	}`)
	d := model.Disk{Dev: "sde", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.SmartFull == nil {
		t.Fatal("SmartFull no se rellenó para un disco ATA")
	}
	if d.SmartFull.Protocol != "ata" {
		t.Errorf("Protocol = %q, esperado ata", d.SmartFull.Protocol)
	}
	if len(d.SmartFull.Attributes) != 3 {
		t.Fatalf("len(Attributes) = %d, esperado 3", len(d.SmartFull.Attributes))
	}
	pend := d.SmartFull.Attributes[2]
	if pend.Name != "Current_Pending_Sector" || pend.ID != 197 || pend.Raw != "4" || pend.WhenFailed != "Past" {
		t.Errorf("attr 197 = %+v", pend)
	}
	if len(d.SmartFull.Selftests) != 2 {
		t.Fatalf("len(Selftests) = %d, esperado 2", len(d.SmartFull.Selftests))
	}
	// smartctl da el porcentaje que FALTA y solo mientras el test corre; la
	// UI muestra el hecho, así que sin campo son 100.
	if st := d.SmartFull.Selftests[0]; st.Type != "Short offline" || st.Percent == nil || *st.Percent != 100 {
		t.Errorf("selftest[0] = %+v (percent=%v)", st, st.Percent)
	}
	if st := d.SmartFull.Selftests[1]; st.Percent == nil {
		t.Error("selftest[1]: Percent nulo, esperaba el 10% hecho (remaining_percent=90)")
	} else if *st.Percent != 10 {
		t.Errorf("selftest[1]: remaining_percent=90 → hecho 10%%, got %d%%", *st.Percent)
	}
	// Count son los errores de por vida; la tabla, los últimos 5.
	if d.SmartFull.ErrorLog.Count != 614 || len(d.SmartFull.ErrorLog.Entries) != 2 {
		t.Fatalf("error log = %+v", d.SmartFull.ErrorLog)
	}
	e := d.SmartFull.ErrorLog.Entries[0]
	if e.Number != 614 || e.LifetimeHours != 10643 || !strings.Contains(e.Detail, "UNC at LBA") {
		t.Errorf("error[0] = %+v", e)
	}
}

// U1 — NVMe: el health log se mapea a atributos y el self-test a selftests.
func TestParseSmartDetail_NVMe(t *testing.T) {
	out := []byte(`{
		"model_name": "Samsung SSD 990 PRO", "serial_number": "TEST0006",
		"smart_status": {"passed": true},
		"power_on_time": {"hours": 123},
		"nvme_smart_health_information_log": {"temperature": 42, "available_spare": 100, "critical_warning": 0},
		"nvme_self_test_log": {"nsid": -1, "current_self_test_operation": {"value": 0, "string": "No self-test in progress"}, "table": [
			{"self_test_code": {"value": 1, "string": "Short"}, "self_test_result": {"value": 0, "string": "Completed without error"}, "power_on_hours": 120}
		]}
	}`)
	d := model.Disk{Dev: "nvme0n1", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.SmartFull == nil {
		t.Fatal("SmartFull no se rellenó para NVMe")
	}
	if d.SmartFull.Protocol != "nvme" {
		t.Errorf("Protocol = %q, esperado nvme", d.SmartFull.Protocol)
	}
	if len(d.SmartFull.Attributes) != 3 {
		t.Fatalf("len(Attributes) = %d, esperado 3 (health log)", len(d.SmartFull.Attributes))
	}
	if d.SmartFull.Attributes[0].Name != "temperature" || d.SmartFull.Attributes[0].Raw != "42" {
		t.Errorf("attr temp = %+v", d.SmartFull.Attributes[0])
	}
	if len(d.SmartFull.Selftests) != 1 {
		t.Fatalf("len(Selftests) = %d, esperado 1", len(d.SmartFull.Selftests))
	}
	st := d.SmartFull.Selftests[0]
	if st.Type != "Short" || st.Status != "Completed without error" || st.LifetimeHours != 120 {
		t.Errorf("selftest = %+v", st)
	}
	// El log NVMe no trae porcentaje por entrada: nulo, no 0 (que la UI
	// pintaría como "no hizo nada").
	if st.Percent != nil {
		t.Errorf("Percent = %v, esperado nulo en NVMe", *st.Percent)
	}
}

// U1 — disco sin SMART (eMMC/USB): SmartFull debe quedar nil y no fallar.
func TestParseSmartDetail_SinSmart(t *testing.T) {
	out, err := os.ReadFile("testdata/smart_mmcblk0_nosmart.json")
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	d := model.Disk{Dev: "mmcblk0", Smart: "unknown", SmartDetail: "no disponible"}
	if err := parseSmartJSON(out, &d); err != nil {
		t.Fatalf("parseSmartJSON: %v", err)
	}
	if d.SmartFull != nil {
		t.Error("SmartFull debería ser nil para un disco sin SMART")
	}
}

// Clasificación por tipo de disco para los umbrales de temperatura (#166).
func TestKindFromName(t *testing.T) {
	cases := map[string]string{
		"nvme0n1": "nvme",
		"nvme1n1": "nvme",
		"sda":     "",
		"mmcblk0": "",
	}
	for name, want := range cases {
		if got := kindFromName(name); got != want {
			t.Errorf("kindFromName(%q) = %q, esperaba %q", name, got, want)
		}
	}
}

func TestParseSmartJSONRotationRate(t *testing.T) {
	cases := []struct {
		name string
		json string
		in   model.Disk
		want string
	}{
		{"hdd 7200 rpm", `{"rotation_rate":7200}`, model.Disk{}, "hdd"},
		{"ssd 0 rpm", `{"rotation_rate":0}`, model.Disk{}, "ssd"},
		{"sin dato no cambia", `{}`, model.Disk{Kind: "ssd"}, "ssd"},
		{"nvme no se toca", `{"rotation_rate":0}`, model.Disk{Kind: "nvme"}, "nvme"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.in
			if err := parseSmartJSON([]byte(tc.json), &d); err != nil {
				t.Fatalf("parseSmartJSON: %v", err)
			}
			if d.Kind != tc.want {
				t.Fatalf("Kind = %q, esperaba %q", d.Kind, tc.want)
			}
		})
	}
}
