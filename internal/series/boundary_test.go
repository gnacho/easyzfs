// boundary_test.go — dónde acaba el agregado diario y empieza la tabla cruda
// (#324).
//
// Lo que no puede volver a pasar: la frontera se calculaba con RETENTION_DAYS,
// dando por hecho que la tabla cruda contiene exactamente esos días. En cuanto
// el ajuste cambiaba dejaba de ser cierto, y subirlo de 30 a 90 hacía que el
// tramo de 31 a 90 días se le pidiera a la tabla cruda -purgada ahí hacía
// meses- mientras series_daily lo tenía y no se consultaba nunca.
package series

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"easyzfs/internal/db"
)

func baseConHistorico(t *testing.T, diasCrudos, diasDiarios int) (*sql.DB, time.Time) {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx := context.Background()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// El agregado diario cubre lo que el rollup nocturno fue dejando atrás:
	// desde diasDiarios hasta el día siguiente al último crudo.
	for i := diasCrudos + 1; i <= diasDiarios; i++ {
		day := now.AddDate(0, 0, -i).Format("2006-01-02")
		if _, err := d.ExecContext(ctx,
			"INSERT INTO series_daily(source, day, avg, min, max, count) VALUES (?,?,?,?,?,?)",
			"pool.tank.used_pct", day, 50.0, 50.0, 50.0, 10); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= diasCrudos; i++ {
		ts := now.AddDate(0, 0, -i).Format("2006-01-02T15:04:05Z")
		if _, err := d.ExecContext(ctx,
			"INSERT INTO series(source, ts, value) VALUES (?,?,?)",
			"pool.tank.used_pct", ts, 60.0); err != nil {
			t.Fatal(err)
		}
	}
	return d, now
}

func enLaFranja(pts []Point, desde, hasta int64) int {
	n := 0
	for _, p := range pts {
		if p.Ts >= desde && p.Ts <= hasta {
			n++
		}
	}
	return n
}

// El caso medido: 30 días de crudas y agregado diario hasta 200 días atrás. El
// tramo 31-90 existe en series_daily y tiene que salir en la consulta,
// independientemente de lo que valga RETENTION_DAYS.
func TestElDiarioSaleAunqueLaRetencionDigaOtraCosa(t *testing.T) {
	d, now := baseConHistorico(t, 30, 200)
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(context.Background(), d, "pool.tank.used_pct", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	franja := enLaFranja(pts, now.AddDate(0, 0, -90).Unix(), now.AddDate(0, 0, -31).Unix())
	if franja < 55 {
		t.Errorf("en la franja de 31 a 90 días atrás hay %d puntos de los 60 que tiene "+
			"series_daily (total devuelto: %d)", franja, len(pts))
	}
	// Y el histórico entero sigue ahí: 170 días de agregado + 31 de crudas.
	if len(pts) < 190 {
		t.Errorf("la consulta de 365 días devolvió %d puntos, esperaba ~201", len(pts))
	}
}

// Sin una sola muestra cruda -fuente que dejó de recogerse, o retención muy
// corta- todo tiene que salir del agregado diario en vez de quedarse vacío.
func TestSinCrudasTodoSaleDelDiario(t *testing.T) {
	d, _ := baseConHistorico(t, -1, 100) // -1 → ni una cruda
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(context.Background(), d, "pool.tank.used_pct", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) < 95 {
		t.Errorf("sin crudas devolvió %d puntos, esperaba los ~100 días del agregado", len(pts))
	}
}

// Y el caso corriente, el de una instalación que lleva poco tiempo: solo
// crudas, sin agregado todavía.
func TestSoloCrudasSinAgregado(t *testing.T) {
	d, _ := baseConHistorico(t, 5, 0)
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(context.Background(), d, "pool.tank.used_pct", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	// 5 o 6: el extremo superior del rango es exclusivo (ts < to) y la muestra
	// del segundo en curso entra o no según en qué segundo caiga la consulta.
	if len(pts) < 5 || len(pts) > 6 {
		t.Errorf("devolvió %d puntos, esperaba las 6 muestras crudas (5 si la última cae en el mismo segundo que el final del rango)", len(pts))
	}
}

// Las dos tablas no pueden solaparse en la frontera: el mismo día no debe
// aparecer dos veces, una por el agregado y otra por las crudas.
func TestSinDuplicadosEnLaFrontera(t *testing.T) {
	d, now := baseConHistorico(t, 10, 40)
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(context.Background(), d, "pool.tank.used_pct", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	porDia := map[string]int{}
	for _, p := range pts {
		porDia[time.Unix(p.Ts, 0).UTC().Format("2006-01-02")]++
	}
	for dia, n := range porDia {
		if n > 1 {
			t.Errorf("el día %s aparece %d veces", dia, n)
		}
	}
	// Y los dos días que se tocan en la frontera tienen que estar: el más
	// antiguo con cruda (que viene de la tabla cruda) y el inmediatamente
	// anterior (que viene del agregado). Recortar el agregado un día de más
	// deja justo ahí un hueco que no se ve en el total.
	frontera := now.AddDate(0, 0, -10).Format("2006-01-02")
	if porDia[frontera] == 0 {
		t.Errorf("falta el día de la frontera %s; los días presentes son %d", frontera, len(porDia))
	}
	anterior := now.AddDate(0, 0, -11).Format("2006-01-02")
	if porDia[anterior] == 0 {
		t.Errorf("falta el día %s, el último del agregado antes de la frontera", anterior)
	}
	// Los puntos salen ordenados por ts, que es lo que espera la gráfica.
	for i := 1; i < len(pts); i++ {
		if pts[i].Ts < pts[i-1].Ts {
			t.Fatalf("punto %d (%d) va antes que el anterior (%d)", i, pts[i].Ts, pts[i-1].Ts)
		}
	}
}

// El solape que SÍ ocurre cada noche: el rollup corre a las 03:30, agrega las
// crudas del día que ya pasaron el corte y las borra, y deja en el agregado un
// punto PARCIAL de ese mismo día del que todavía quedan crudas. Si el agregado
// se pidiera hasta el final del rango, ese día saldría dos veces: una por su
// media parcial y otra por cada muestra cruda que quedó.
func TestElDiaDeLaFronteraNoSaleDosVeces(t *testing.T) {
	d, now := baseConHistorico(t, 10, 40)
	frontera := now.AddDate(0, 0, -10).Format("2006-01-02")
	if _, err := d.ExecContext(context.Background(),
		"INSERT INTO series_daily(source, day, avg, min, max, count) VALUES (?,?,?,?,?,?)",
		"pool.tank.used_pct", frontera, 55.0, 55.0, 55.0, 4); err != nil {
		t.Fatal(err)
	}
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(context.Background(), d, "pool.tank.used_pct", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, p := range pts {
		if time.Unix(p.Ts, 0).UTC().Format("2006-01-02") == frontera {
			n++
		}
	}
	if n != 1 {
		t.Errorf("el día de la frontera (%s) aparece %d veces, esperaba 1: "+
			"el agregado parcial de ese día y sus crudas se estarían sumando", frontera, n)
	}
}

// La frontera es de CADA fuente, no de la tabla. Una instalación tiene varias
// (un pool viejo, un disco recién puesto) y la muestra cruda más antigua de una
// no dice nada de la otra.
func TestLaFronteraEsPorFuente(t *testing.T) {
	d, now := baseConHistorico(t, 30, 200) // pool.tank.used_pct
	ctx := context.Background()
	// Un disco nuevo: agregado diario hasta ayer y crudas solo de hoy.
	for i := 1; i <= 50; i++ {
		day := now.AddDate(0, 0, -i).Format("2006-01-02")
		if _, err := d.ExecContext(ctx,
			"INSERT INTO series_daily(source, day, avg, min, max, count) VALUES (?,?,?,?,?,?)",
			"disk.sdz.temp", day, 40.0, 40.0, 40.0, 10); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO series(source, ts, value) VALUES (?,?,?)",
		"disk.sdz.temp", now.Add(-time.Hour).Format("2006-01-02T15:04:05Z"), 41.0); err != nil {
		t.Fatal(err)
	}
	from, to, err := ParseDays(365)
	if err != nil {
		t.Fatal(err)
	}
	pts, err := Range(ctx, d, "disk.sdz.temp", from, to, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) < 50 {
		t.Errorf("la fuente nueva devolvió %d puntos, esperaba sus 50 días de agregado "+
			"más la muestra de hoy; con una frontera global se le aplicaría la de otra fuente", len(pts))
	}
}
