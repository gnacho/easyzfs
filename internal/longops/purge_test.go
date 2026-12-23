package longops

import (
	"testing"
	"time"

	"easyzfs/internal/hub"
)

// Las ops terminadas hace más de doneTTL se purgaban solo en List(), que solo
// llama GET /api/longops. La replicación programada lanza una op por
// ejecución: sin nadie mirando la UI, la lista crecía durante toda la vida del
// daemon. Lanzar una op nueva también purga.
func TestStartPurgaLasTerminadasViejas(t *testing.T) {
	m := New(hub.NewHub())
	viejo := time.Now().Add(-2 * doneTTL)
	for i := 0; i < 100; i++ {
		m.ops = append(m.ops, &Op{ID: "viejo", Status: StatusDone, Ended: &viejo})
	}
	op, err := m.Start("test", "x", "true")
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	n := len(m.ops)
	m.mu.Unlock()
	if n != 1 {
		t.Errorf("ops en memoria = %d tras lanzar una nueva, esperaba 1", n)
	}
	if _, err := m.Get(op.ID); err != nil {
		t.Errorf("la op nueva no está: %v", err)
	}
}
