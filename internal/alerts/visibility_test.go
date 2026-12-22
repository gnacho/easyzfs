// visibility_test.go — una alerta activa no puede caerse del LIMIT de List
// (#246). Todos los consumidores (panel, campana, resumen de portada, tool
// MCP) filtran por "activa" DESPUÉS del corte, así que si el corte se la come,
// las cuatro superficies dicen a la vez que no pasa nada.
package alerts

import (
	"context"
	"testing"
	"time"
)

// buryUnderAcked crea una alerta activa con kind (refrescable, como las del
// colector) y n alertas posteriores ya reconocidas encima.
func buryUnderAcked(t *testing.T, a *Alerter, n int) int64 {
	t.Helper()
	ctx := context.Background()
	a.RaiseKind(ctx, "crit", "pool:tank", "tank", "pool DEGRADED", "pool_state", nil)
	var id int64
	if err := a.db.QueryRowContext(ctx,
		"SELECT id FROM alerts WHERE kind='pool_state'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := a.db.ExecContext(ctx,
			"INSERT INTO alerts(ts, level, source, target, message, acked_at) VALUES (?,?,?,?,?,?)",
			time.Now().UTC().Format(time.RFC3339), "warn", "scrub", "tank",
			"scrub terminado", time.Now().UTC().Format("2006-01-02 15:04:05"),
		); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func hasID(t *testing.T, a *Alerter, limit int, id int64) bool {
	t.Helper()
	list, err := a.List(context.Background(), limit)
	if err != nil {
		t.Fatal(err)
	}
	for _, al := range list {
		if al.ID == id {
			return true
		}
	}
	return false
}

func TestListKeepsActiveAlertsInsideTheLimit(t *testing.T) {
	a, done := newTestAlerter(t)
	defer done()
	ctx := context.Background()

	id := buryUnderAcked(t, a, 120)

	// La condición sigue: el colector refresca la alerta, que pasa a tener ts
	// de ahora mismo pero conserva su id antiguo.
	a.RaiseKind(ctx, "crit", "pool:tank", "tank", "pool DEGRADED (vdev sdb FAULTED)", "pool_state", nil)

	// El límite de los consumidores reales: 100 (panel, campana, MCP) y 3
	// (resumen de la portada), que es el más estrecho de todos.
	for _, limit := range []int{100, 3} {
		if !hasID(t, a, limit, id) {
			t.Errorf("List(%d) no incluye la alerta crítica activa (id=%d)", limit, id)
		}
	}
}

// Y la alerta tiene que estar la PRIMERA, no solo dentro: el resumen de
// portada enseña 3 y la campana mira la lista entera.
func TestListPutsActiveAlertsFirst(t *testing.T) {
	a, done := newTestAlerter(t)
	defer done()

	id := buryUnderAcked(t, a, 5)

	list, err := a.List(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("lista vacía")
	}
	if list[0].ID != id {
		t.Errorf("la primera alerta es id=%d (acked=%v), esperaba la activa id=%d",
			list[0].ID, list[0].Acked, id)
	}
}

// Dentro de cada grupo se mantiene la recencia: lo nuevo primero.
func TestListStillSortsByRecencyWithinEachGroup(t *testing.T) {
	a, done := newTestAlerter(t)
	defer done()
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if _, err := a.db.ExecContext(ctx,
			"INSERT INTO alerts(ts, level, source, target, message) VALUES (?,?,?,?,?)",
			time.Now().UTC().Format(time.RFC3339), "warn", "s", "tank", "activa",
		); err != nil {
			t.Fatal(err)
		}
	}
	list, err := a.List(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("esperaba 3 alertas, hay %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i-1].ID < list[i].ID {
			t.Errorf("orden roto dentro del grupo: id=%d antes que id=%d", list[i-1].ID, list[i].ID)
		}
	}
}

// Counts mira la tabla, no una página: era la otra mitad del fallo, porque el
// recuento de no leídas se derivaba de List(100).
func TestCountsAreNotCappedByTheListLimit(t *testing.T) {
	a, done := newTestAlerter(t)
	defer done()
	ctx := context.Background()

	buryUnderAcked(t, a, 120)

	total, unacked, err := a.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if total != 121 {
		t.Errorf("total=%d, esperaba 121", total)
	}
	if unacked != 1 {
		t.Errorf("sin reconocer=%d, esperaba 1", unacked)
	}

	// Con más activas que el límite, el recuento tampoco se topa.
	for i := 0; i < 150; i++ {
		if _, err := a.db.ExecContext(ctx,
			"INSERT INTO alerts(ts, level, source, target, message) VALUES (?,?,?,?,?)",
			time.Now().UTC().Format(time.RFC3339), "warn", "s", "tank", "activa",
		); err != nil {
			t.Fatal(err)
		}
	}
	if _, unacked, err = a.Counts(ctx); err != nil {
		t.Fatal(err)
	}
	if unacked != 151 {
		t.Errorf("sin reconocer=%d, esperaba 151", unacked)
	}
}
