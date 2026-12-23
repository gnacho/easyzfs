package alerts

import (
	"context"
	"testing"
	"time"

	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

// alertasNuevas — cuántos alert.new llegan al hub tras una evaluación. Es el
// mismo punto del que cuelgan webhook, email, canales y push.
func alertasNuevas(sub chan hub.Event) (n int) {
	for {
		select {
		case ev := <-sub:
			if ev.Name == "alert.new" {
				n++
			}
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}

func nivelGuardado(t *testing.T, a *Alerter, source, kind string) string {
	t.Helper()
	var lvl string
	if err := a.db.QueryRow(`SELECT level FROM alerts WHERE source=? AND kind=? AND acked_at IS NULL`,
		source, kind).Scan(&lvl); err != nil {
		t.Fatal(err)
	}
	return lvl
}

// #364: DEGRADED y SUSPENDED son crit los dos, así que no es un escalado de
// nivel sino de estado, y es el caso más urgente que puede contar la app.
// Antes el mensaje se reescribía con 0 alert.new y nadie se enteraba.
func TestUnPoolDegradadoQuePasaASuspendidoNotifica(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	pool := func(st string) []model.Pool {
		return []model.Pool{{Name: "tank", Status: st, TotalBytes: 100, UsedBytes: 10}}
	}
	a.EvaluatePools(ctx, pool("DEGRADED"))
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("DEGRADED: %d alert.new, esperaba 1", n)
	}
	a.EvaluatePools(ctx, pool("SUSPENDED"))
	if n := alertasNuevas(sub); n != 1 {
		t.Errorf("DEGRADED → SUSPENDED: %d alert.new, esperaba 1 (el escalado tiene que avisar)", n)
	}
	if lvl := nivelGuardado(t, a, "pool.tank", "pool_status"); lvl != "crit" {
		t.Errorf("nivel guardado %q, esperaba crit", lvl)
	}
	// Seguir SUSPENDED no vuelve a avisar.
	a.EvaluatePools(ctx, pool("SUSPENDED"))
	if n := alertasNuevas(sub); n != 0 {
		t.Errorf("SUSPENDED otra vez: %d alert.new, esperaba 0", n)
	}
}

// Disco que cruza el umbral crítico (HDD por defecto: aviso 60, crítico 65),
// y después oscila alrededor de él: una notificación por nivel, no una por
// cada cruce.
func TestUnDiscoQueCruzaElCriticoAvisaUnaVezAunqueOscile(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	temp := func(c float64) []model.Disk { return []model.Disk{{Dev: "sda", Kind: "hdd", TempC: &c}} }

	a.EvaluateDisks(ctx, temp(62))
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("62 °C: %d alert.new, esperaba 1", n)
	}
	a.EvaluateDisks(ctx, temp(65))
	if n := alertasNuevas(sub); n != 1 {
		t.Errorf("62 → 65 °C: %d alert.new, esperaba 1 (warn → crit)", n)
	}
	total := 0
	for _, c := range []float64{64, 65, 64, 66, 63, 65} {
		a.EvaluateDisks(ctx, temp(c))
		total += alertasNuevas(sub)
	}
	if total != 0 {
		t.Errorf("oscilando en el umbral: %d alert.new más, esperaba 0", total)
	}
	if lvl := nivelGuardado(t, a, "disk.sda", "disk_temp"); lvl != "crit" {
		t.Errorf("tras oscilar, nivel guardado %q: la alerta activa conserva su pico (crit)", lvl)
	}
}

// Escalado de nivel en un pool: OFFLINE (warn, suele ser un 'zpool offline'
// deliberado) que acaba DEGRADED (crit).
func TestUnPoolOfflineQuePasaADegradadoNotifica(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	pool := func(st string) []model.Pool {
		return []model.Pool{{Name: "tank", Status: st, TotalBytes: 100, UsedBytes: 10}}
	}
	a.EvaluatePools(ctx, pool("OFFLINE"))
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("OFFLINE: %d alert.new, esperaba 1", n)
	}
	a.EvaluatePools(ctx, pool("DEGRADED"))
	if n := alertasNuevas(sub); n != 1 {
		t.Errorf("OFFLINE → DEGRADED: %d alert.new, esperaba 1 (warn → crit)", n)
	}
}
