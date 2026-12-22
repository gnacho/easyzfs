// pool_status_test.go — alertas de estado de pool (issue #223).
package alerts

import (
	"context"
	"testing"

	"easyzfs/internal/model"
)

// statusAlerts devuelve (nivel, mensaje) de la alerta pool_status, o ("","")
// si no se creó ninguna.
func statusAlert(t *testing.T, p model.Pool) (string, string) {
	t.Helper()
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	a.EvaluatePools(context.Background(), []model.Pool{p})
	var level, msg string
	_ = a.db.QueryRow("SELECT level, message FROM alerts WHERE kind='pool_status'").Scan(&level, &msg)
	return level, msg
}

// EL BUG: 'zpool list' devuelve size y alloc como "-" justo cuando el pool
// está en POOL_STATE_UNAVAIL (lib/libzfs/libzfs_pool.c, zpool_get_prop), o sea
// exactamente en el caso FAULTED. parseUint convierte ese "-" en 0 y la guarda
// 'if p.TotalBytes == 0 { continue }' saltaba la comprobación de estado, así
// que la alerta más importante de la app no se disparaba nunca en producción:
// solo con un tamaño legible, que es el caso que ZFS no produce.
func TestEvaluatePools_FaultedWithoutReadableSizeAlerts(t *testing.T) {
	for _, st := range []string{"FAULTED", "DEGRADED", "UNAVAIL"} {
		level, msg := statusAlert(t, model.Pool{Name: "tank", TotalBytes: 0, UsedBytes: 0, Status: st})
		if level != "crit" {
			t.Errorf("%s sin tamaño legible: level=%q msg=%q, se esperaba crit", st, level, msg)
		}
		if msg != "Pool tank "+st {
			t.Errorf("%s: mensaje=%q", st, msg)
		}
	}
}

// Estados que antes no tenían ninguna rama. SUSPENDED es un pool colgado por
// fallo de E/S y REMOVED es un disco arrancado en caliente: ambos salían de
// EvaluatePools sin alerta aunque el tamaño fuese legible.
func TestEvaluatePools_EveryNonOnlineStateAlerts(t *testing.T) {
	cases := map[string]string{
		"DEGRADED": "crit", "FAULTED": "crit", "UNAVAIL": "crit",
		"SUSPENDED": "crit", "REMOVED": "crit",
		"OFFLINE": "warn", "SPLIT": "warn", "UNKNOWN": "warn",
	}
	for st, want := range cases {
		level, msg := statusAlert(t, model.Pool{Name: "tank", TotalBytes: 100, UsedBytes: 10, Status: st})
		if level != want {
			t.Errorf("%s: level=%q msg=%q, se esperaba %q", st, level, msg, want)
		}
	}
}

// No-regresión: un pool sano no alerta, y uno sin estado leído tampoco (el
// colector deja Status vacío hasta la primera pasada; vacío no es "sano", pero
// alertar de ello sería ruido en cada arranque).
func TestEvaluatePools_OnlineRaisesNothing(t *testing.T) {
	for _, st := range []string{"ONLINE", ""} {
		if level, msg := statusAlert(t, model.Pool{Name: "tank", TotalBytes: 100, UsedBytes: 10, Status: st}); level != "" {
			t.Errorf("status=%q generó alerta %s %q", st, level, msg)
		}
	}
}

// La guarda sigue haciendo su trabajo: sin tamaño no hay porcentaje que
// comparar contra los umbrales, así que no debe salir alerta de capacidad (ni
// dividir por cero).
func TestEvaluatePools_NoCapacityAlertWithoutSize(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	a.EvaluatePools(context.Background(), []model.Pool{
		{Name: "tank", TotalBytes: 0, UsedBytes: 0, Status: "FAULTED"},
	})
	var n int
	if err := a.db.QueryRow("SELECT COUNT(*) FROM alerts WHERE kind='pool_capacity'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("alertas de capacidad = %d, se esperaban 0 sin tamaño legible", n)
	}
}

// Un pool lleno Y degradado debe producir las dos alertas, no una.
func TestEvaluatePools_CapacityAndStatusAreIndependent(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	a.EvaluatePools(context.Background(), []model.Pool{
		{Name: "tank", TotalBytes: 100, UsedBytes: 99, Status: "DEGRADED"},
	})
	kinds := map[string]bool{}
	rows, err := a.db.Query("SELECT kind FROM alerts")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatal(err)
		}
		kinds[k] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !kinds["pool_capacity"] || !kinds["pool_status"] {
		t.Errorf("kinds=%v, se esperaban pool_capacity y pool_status", kinds)
	}
}
