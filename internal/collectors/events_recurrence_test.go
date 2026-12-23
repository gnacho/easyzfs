// events_recurrence_test.go — eventos que se repiten tienen que volver a
// avisar aunque la alerta anterior siga sin reconocer.
package collectors

import (
	"context"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/settings"
)

func setupEventsHub(t *testing.T) (*EventsCollector, chan hub.Event, context.Context) {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/ev.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	h := hub.NewHub()
	sub := h.Subscribe("")
	return NewEventsCollector(alerts.New(d, h, st)), sub, context.Background()
}

func avisos(sub chan hub.Event) int {
	n := 0
	for {
		select {
		case ev := <-sub:
			if ev.Name == "alert.new" {
				n++
			}
		case <-time.After(50 * time.Millisecond):
			return n
		}
	}
}

// Fin de scrub y de resilver son sucesos sueltos, no un estado que dure: el
// scrub de la semana que viene es una noticia nueva aunque nadie haya
// reconocido el aviso del anterior. Con el dedupe por (source, kind) el
// segundo solo refrescaba la fila, sin avisar.
func TestEventosSueltosAvisanCadaVez(t *testing.T) {
	c, sub, ctx := setupEventsHub(t)
	resilverStart := strings.ReplaceAll(blkResilverFinish, "resilver_finish", "resilver_start")
	for _, tc := range []struct{ nombre, blk string }{
		{"scrub_finish", blkScrubFinish},
		{"resilver_finish", blkResilverFinish},
		{"resilver_start", resilverStart},
	} {
		dispatchBlock(c, ctx, tc.blk)
		if n := avisos(sub); n != 1 {
			t.Fatalf("%s primero: %d alert.new, esperaba 1", tc.nombre, n)
		}
		dispatchBlock(c, ctx, tc.blk)
		if n := avisos(sub); n != 1 {
			t.Errorf("%s segundo: %d alert.new, esperaba 1 (es otro suceso)", tc.nombre, n)
		}
	}
}

// Un disco que falla, se recupera (ONLINE) y vuelve a fallar son dos
// incidentes. Sin despejar al volver a ONLINE, el segundo FAULTED era un
// refresco callado de la alerta vieja.
func TestVdevQueVuelveAFallarTrasRecuperarseAvisa(t *testing.T) {
	c, sub, ctx := setupEventsHub(t)
	online := strings.Replace(blkStatechange, `vdev_state = "FAULTED"`, `vdev_state = "ONLINE"`, 1)
	if online == blkStatechange {
		t.Fatal("el bloque de prueba no tiene vdev_state FAULTED")
	}
	dispatchBlock(c, ctx, blkStatechange)
	if n := avisos(sub); n != 1 {
		t.Fatalf("FAULTED: %d alert.new, esperaba 1", n)
	}
	// Repetido sin recuperarse: el mismo incidente, no avisa otra vez.
	dispatchBlock(c, ctx, blkStatechange)
	if n := avisos(sub); n != 0 {
		t.Errorf("FAULTED repetido: %d alert.new, esperaba 0", n)
	}
	dispatchBlock(c, ctx, online)
	if n := avisos(sub); n != 0 {
		t.Errorf("ONLINE: %d alert.new, esperaba 0 (recuperarse no es una alerta)", n)
	}
	dispatchBlock(c, ctx, blkStatechange)
	if n := avisos(sub); n != 1 {
		t.Errorf("FAULTED tras ONLINE: %d alert.new, esperaba 1 (incidente nuevo)", n)
	}
}
