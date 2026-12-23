package alerts

import (
	"context"
	"testing"
	"time"

	"easyzfs/internal/model"
)

// #398: una condición que desaparece y vuelve con la alerta aún sin
// reconocer es un episodio nuevo y se notifica. Antes: silencio.
func TestUnaRecaidaTrasDespejarseNotifica(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	pool := func(st string) []model.Pool {
		return []model.Pool{{Name: "tank", Status: st, TotalBytes: 100, UsedBytes: 10}}
	}
	want := map[int]int{0: 1, 1: 0, 2: 0, 3: 1, 4: 0}
	for i, st := range []string{"DEGRADED", "ONLINE", "ONLINE", "DEGRADED", "DEGRADED"} {
		a.EvaluatePools(ctx, pool(st))
		if n := alertasNuevas(sub); n != want[i] {
			t.Errorf("pasada %d (%s): alert.new=%d, esperaba %d", i, st, n, want[i])
		}
	}
	var filas int
	if err := a.db.QueryRow(`SELECT COUNT(*) FROM alerts WHERE source='pool.tank' AND kind='pool_status'`).Scan(&filas); err != nil {
		t.Fatal(err)
	}
	if filas != 1 {
		t.Errorf("filas = %d, esperaba 1 (misma fila reabierta)", filas)
	}
}

// La temperatura necesita bajar 5 °C del aviso para darse por despejada: un
// disco que oscila sobre el umbral avisa una sola vez. Y en la recaída manda
// el nivel de ahora, no el pico anterior.
func TestTemperaturaConHisteresisYNivelActual(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	st, _ := a.st.Load(ctx)
	warn, crit := float64(st.DiskTempHDDWarn), float64(st.DiskTempHDDCrit)
	d := func(c float64) []model.Disk { return []model.Disk{{Dev: "sda", Kind: "hdd", TempC: &c, Smart: "ok"}} }
	pasos := []struct {
		c float64
		n int
	}{
		{crit, 1},     // crit
		{warn - 1, 0}, // por debajo del aviso, pero dentro del margen: no despeja
		{crit, 0},     // sigue siendo el mismo episodio
		{warn - 6, 0}, // despeja
		{warn, 1},     // recaída: nuevo episodio, a nivel warn
	}
	for i, p := range pasos {
		a.EvaluateDisks(ctx, d(p.c))
		if n := alertasNuevas(sub); n != p.n {
			t.Errorf("paso %d (%.0f °C): alert.new=%d, esperaba %d", i, p.c, n, p.n)
		}
	}
	if lvl := nivelGuardado(t, a, "disk.sda", "disk_temp"); lvl != "warn" {
		t.Errorf("nivel tras la recaída = %s, esperaba warn", lvl)
	}
}

// Un pool que deja de verse, vuelve y deja de verse otra vez: el segundo
// "no importado" también avisa.
func TestUnPoolQueDesapareceDosVecesAvisaDosVeces(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	a.SetPoolMissingAfter(time.Minute)
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	envejecer := func() {
		stale := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
		if _, err := a.db.Exec(`INSERT INTO known_pools(name, first_seen_at, last_seen_at) VALUES('tank',?,?)
			ON CONFLICT(name) DO UPDATE SET last_seen_at=excluded.last_seen_at`, stale, stale); err != nil {
			t.Fatal(err)
		}
	}
	envejecer()
	a.EvaluatePools(ctx, nil)
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("primera desaparición: alert.new=%d, esperaba 1", n)
	}
	a.EvaluatePools(ctx, []model.Pool{{Name: "tank", Status: "ONLINE", TotalBytes: 100, UsedBytes: 10}})
	if n := alertasNuevas(sub); n != 0 {
		t.Fatalf("al volver: alert.new=%d, esperaba 0", n)
	}
	envejecer()
	a.EvaluatePools(ctx, nil)
	if n := alertasNuevas(sub); n != 1 {
		t.Errorf("segunda desaparición: alert.new=%d, esperaba 1", n)
	}
}
