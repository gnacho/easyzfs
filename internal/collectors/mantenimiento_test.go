package collectors

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"easyzfs/internal/db"
)

// arnesSeries — BD con 40 días de crudas, una por hora, desplazadas media hora.
// Sin el desplazamiento una muestra cae EXACTAMENTE en ahora-30d: el rollup la
// deja (su 'now' aún no ha pasado de segundo) y el recuento posterior, con un
// 'now' un segundo mayor, ya la cuenta como vieja. Con -race en CI pasaba.
func arnesSeries(t *testing.T) *sql.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	ahora := time.Now().UTC()
	for h := 0; h < 40*24; h++ {
		ts := ahora.Add(-time.Duration(h)*time.Hour - 30*time.Minute).Format(time.RFC3339)
		if _, err := d.Exec(`INSERT INTO series(source, ts, value) VALUES('pool.tank.used_pct', ?, 50)`, ts); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func contar(t *testing.T, d *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := d.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

const crudasViejas = `SELECT COUNT(*) FROM series WHERE ts < strftime('%Y-%m-%dT%H:%M:%SZ','now','-30 days')`

// #354: si el rollup falla, las crudas viejas tienen que seguir ahí para que
// la pasada de mañana las agregue. Antes un PurgeSeries posterior las borraba
// sin haberlas agregado: 239 fuera, 0 filas en series_daily.
func TestUnRollupFallidoConservaLasCrudas(t *testing.T) {
	d := arnesSeries(t)
	antes := contar(t, d, crudasViejas)
	if antes == 0 {
		t.Fatal("el arnés no ha dejado crudas viejas que agregar")
	}
	if _, err := d.Exec(`CREATE TRIGGER rompe BEFORE INSERT ON series_daily
		BEGIN SELECT RAISE(ABORT, 'rollup roto a proposito'); END`); err != nil {
		t.Fatal(err)
	}
	NewMantenimiento(d, 30).purge(context.Background())

	if despues := contar(t, d, crudasViejas); despues != antes {
		t.Errorf("con el rollup fallido quedan %d de %d crudas viejas: se han borrado "+
			"datos que nunca llegaron a series_daily", despues, antes)
	}
}

// Y con el rollup sano, la purga sigue ocurriendo: quitar la llamada redundante
// no puede dejar las crudas sin borrar.
func TestUnRollupSanoAgregaYPurga(t *testing.T) {
	d := arnesSeries(t)
	antes := contar(t, d, crudasViejas)
	NewMantenimiento(d, 30).purge(context.Background())

	if n := contar(t, d, crudasViejas); n != 0 {
		t.Errorf("tras el mantenimiento siguen %d crudas con más de 30 días", n)
	}
	var total int
	if err := d.QueryRow(`SELECT COALESCE(SUM(count),0) FROM series_daily`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != antes {
		t.Errorf("series_daily agrega %d muestras y se purgaron %d: no cuadra", total, antes)
	}
}
