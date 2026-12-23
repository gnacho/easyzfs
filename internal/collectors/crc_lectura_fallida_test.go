// crc_lectura_fallida_test.go — una lectura SMART fallida no puede convertir
// el histórico de CRC en errores nuevos.
package collectors

import (
	"testing"

	"easyzfs/internal/model"
)

// UDMA_CRC_Error_Count es de por vida y no baja nunca. Si smartctl falla una
// pasada (timeout con el disco ocupado, salida no parseable), el disco llega
// con CrcErrors=0. Guardar ese 0 como previo hacía que la pasada siguiente
// contase todo el histórico como "+N nuevos": warn y notificación falsos.
func TestLecturaSmartFallidaNoInventaCrcNuevos(t *testing.T) {
	c := &SmartCollector{prevCRC: map[string]int64{}}
	pasada := func(crc int64, smart string) model.Disk {
		ds := []model.Disk{{Dev: "sda", Serial: "AAA", CrcErrors: crc, Smart: smart, SmartDetail: "x"}}
		c.applyCrcDeltas(ds)
		return ds[0]
	}
	pasada(500, "ok")
	if d := pasada(0, "unknown"); d.CrcRecent != 0 {
		t.Fatalf("lectura fallida: CrcRecent=%d, esperaba 0", d.CrcRecent)
	}
	if d := pasada(500, "ok"); d.CrcRecent != 0 || d.Smart != "ok" {
		t.Errorf("tras una lectura fallida: CrcRecent=%d smart=%s, esperaba 0/ok (no hay errores nuevos)", d.CrcRecent, d.Smart)
	}
	if d := pasada(503, "ok"); d.CrcRecent != 3 {
		t.Errorf("crecimiento real: CrcRecent=%d, esperaba 3", d.CrcRecent)
	}
}
