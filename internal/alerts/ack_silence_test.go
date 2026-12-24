package alerts

import (
	"context"
	"testing"

	"easyzfs/internal/model"
)

func ackActiva(t *testing.T, a *Alerter, source, kind string) {
	t.Helper()
	var id int64
	if err := a.db.QueryRow(`SELECT id FROM alerts WHERE source=? AND kind=? AND acked_at IS NULL`,
		source, kind).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := a.Ack(context.Background(), id); err != nil {
		t.Fatal(err)
	}
}

func sinReconocer(t *testing.T, a *Alerter) (n int) {
	t.Helper()
	if err := a.db.QueryRow(`SELECT count(*) FROM alerts WHERE acked_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// #368: reconocer un pool DEGRADED lo silencia mientras siga DEGRADED. Si
// empeora (SUSPENDED) avisa; si vuelve a ONLINE y recae, avisa otra vez.
func TestReconocerSilenciaHastaQueSeDespeje(t *testing.T) {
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
	ackActiva(t, a, "pool.tank", "pool_status")

	for i := 0; i < 3; i++ {
		a.EvaluatePools(ctx, pool("DEGRADED"))
	}
	if n := alertasNuevas(sub); n != 0 {
		t.Fatalf("sigue DEGRADED tras el ack: %d alert.new, esperaba 0", n)
	}
	if n := sinReconocer(t, a); n != 0 {
		t.Fatalf("sigue DEGRADED tras el ack: %d sin reconocer, esperaba 0", n)
	}

	// Escalada: no estaba en lo reconocido.
	a.EvaluatePools(ctx, pool("SUSPENDED"))
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("DEGRADED reconocido → SUSPENDED: %d alert.new, esperaba 1", n)
	}
	ackActiva(t, a, "pool.tank", "pool_status")
	a.EvaluatePools(ctx, pool("SUSPENDED"))
	if n := alertasNuevas(sub); n != 0 {
		t.Fatalf("SUSPENDED reconocido: %d alert.new, esperaba 0", n)
	}

	// Se despeja y recae: episodio nuevo.
	a.EvaluatePools(ctx, pool("ONLINE"))
	a.EvaluatePools(ctx, pool("DEGRADED"))
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("recaída tras ONLINE: %d alert.new, esperaba 1", n)
	}
}

// Los sucesos sin señal de despejado no se silencian: tras el ack, errores
// nuevos en un vdev vuelven a avisar.
func TestReconocerNoSilenciaSucesosSinDespejado(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	sub := a.hub.Subscribe("")
	ctx := context.Background()
	p := poolConVdevs("tank", model.Vdev{Dev: "sdb", Status: "ONLINE", CksumRecent: 3})
	a.EvaluatePools(ctx, []model.Pool{p})
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("errores nuevos: %d alert.new, esperaba 1", n)
	}
	ackActiva(t, a, "vdeverr.tank.sdb", "vdev_errors")
	a.EvaluatePools(ctx, []model.Pool{p})
	if n := alertasNuevas(sub); n != 1 {
		t.Fatalf("más errores tras el ack: %d alert.new, esperaba 1", n)
	}
}
