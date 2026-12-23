package collectors

import (
	"fmt"
	"strings"
	"testing"
)

// #356: el eid de 'zpool events' es monótono durante la vida del MÓDULO zfs
// ('static uint64_t zevent_eid = 0' en module/zfs/fm.c), no del proceso. Tras
// recargar el módulo con EasyZFS vivo, el contador vuelve a 1 y antes se
// descartaba todo evento nuevo hasta alcanzar el lastEID viejo: 0 de 200.
func evConEID(eid uint64, sec int64) map[string]string {
	return map[string]string{"eid": fmt.Sprintf("0x%x", eid), "time": fmt.Sprintf("0x%x 0x0", sec)}
}

func TestUnContadorReiniciadoNoSilenciaLosEventosNuevos(t *testing.T) {
	const t0 = int64(1_800_000_000)
	c := &EventsCollector{since: t0 - 3600}
	// Vida anterior del módulo: hasta el eid 5000.
	for e := uint64(4990); e <= 5000; e++ {
		c.fresh(evConEID(e, t0))
	}
	// Recarga: eids desde 1, con horas posteriores.
	aceptados := 0
	for e := uint64(1); e <= 200; e++ {
		if c.fresh(evConEID(e, t0+60+int64(e))) {
			aceptados++
		}
	}
	if aceptados != 200 {
		t.Errorf("tras reiniciarse el contador de eids se aceptaron %d de 200 eventos nuevos", aceptados)
	}
}

// Y lo que ya se protegía no se rompe: tras reconectar, 'zpool events -f'
// reproduce el búfer, y eso son eids ya vistos con horas ya vistas.
func TestTrasReconectarElTramoRepetidoSigueDescartandose(t *testing.T) {
	const t0 = int64(1_800_000_000)
	c := &EventsCollector{since: t0 - 3600}
	for e := uint64(1); e <= 50; e++ {
		if !c.fresh(evConEID(e, t0+int64(e))) {
			t.Fatalf("evento %d de la primera pasada descartado", e)
		}
	}
	for e := uint64(1); e <= 50; e++ {
		if c.fresh(evConEID(e, t0+int64(e))) {
			t.Errorf("evento %d repetido tras reconectar aceptado otra vez", e)
		}
	}
	// Tampoco cuando hay un reinicio en medio: el tramo nuevo se acepta una
	// vez y su repetición no.
	for e := uint64(1); e <= 10; e++ {
		c.fresh(evConEID(e, t0+1000+int64(e)))
	}
	for e := uint64(1); e <= 10; e++ {
		if c.fresh(evConEID(e, t0+1000+int64(e))) {
			t.Errorf("evento %d del tramo posterior al reinicio aceptado dos veces", e)
		}
	}
}

// Tubería completa con un evento real: un vdev que pasa a FAULTED después de
// recargar el módulo tiene que acabar en alerta.
func TestTrasRecargarElModuloUnFalloDeVdevAlerta(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	c.since = 0x68990000
	// Vida anterior del módulo: miles de history_event de los propios jobs.
	c.lastEID = 5000
	c.lastSec = 0x6899c000 // anterior a blkStatechange (0x6899c640, eid 0x2e)
	scanEvents(strings.NewReader(blkStatechange+"\n"), func(b string) { c.onBlock(ctx, b) })
	list, err := al.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("%d alertas tras la recarga del módulo, esperaba 1 (el vdev FAULTED)", len(list))
	}
}
