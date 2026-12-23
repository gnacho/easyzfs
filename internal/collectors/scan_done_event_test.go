package collectors

import (
	"testing"
	"time"

	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

// scrubEventos - cuántos scrub.progress hay ahora mismo en el canal.
func scrubEventos(ch chan hub.Event) int {
	n := 0
	for {
		select {
		case ev := <-ch:
			if ev.Name == "scrub.progress" {
				n++
			}
		default:
			return n
		}
	}
}

// Un scan que empieza y acaba entre dos recolectas deja el pct en 100, igual
// que el anterior: sin mirar la fecha no se emitía nada y la vista seguía con
// la fecha y los errores del scan viejo hasta recargar (#463).
func TestUnScanEntreDosRecolectasTambienSePublica(t *testing.T) {
	h := hub.NewHub()
	ch := h.Subscribe("")
	c := &ZpoolCollector{h: h, prevStatus: map[string]string{}, prevPct: map[string]int{}, prevDoneTs: map[string]time.Time{}}
	t1 := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	pool := func(ts time.Time) []model.Pool {
		return []model.Pool{{Name: "tank", Status: "ONLINE", Scrub: model.ScrubInfo{State: "done", Kind: "scrub", Pct: 100, Ts: ts}}}
	}

	c.publishChanges(pool(t1))
	if n := scrubEventos(ch); n != 1 {
		t.Fatalf("primera recolecta: %d scrub.progress, esperaba 1", n)
	}
	c.publishChanges(pool(t1))
	if n := scrubEventos(ch); n != 0 {
		t.Fatalf("mismo scan: %d scrub.progress, esperaba 0", n)
	}
	c.publishChanges(pool(t1.Add(time.Hour)))
	if n := scrubEventos(ch); n != 1 {
		t.Fatalf("scan nuevo entre recolectas: %d scrub.progress, esperaba 1", n)
	}
	c.publishChanges(pool(t1.Add(time.Hour)))
	if n := scrubEventos(ch); n != 0 {
		t.Fatalf("repetido: %d scrub.progress, esperaba 0", n)
	}
}
