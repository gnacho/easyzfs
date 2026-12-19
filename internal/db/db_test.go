// db_test.go — las migraciones nuevas (push origin, preferencias, quiet hours
// y cola) aplican limpio sobre una BD creada con versiones anteriores.
package db

import (
	"context"
	"testing"
	"time"
)

// Una BD que se quedó en la v5 (antes de push origin/preferencias/quiet hours)
// debe migrar a la versión actual sin errores y con todas las tablas/columnas.
func TestMigrateDesdeVersionesAnteriores(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/vieja.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	// Simula una instalación antigua: solo las 5 primeras migraciones.
	for i, m := range migrations[:5] {
		if _, err := d.ExecContext(ctx, m); err != nil {
			t.Fatalf("migración inicial %d: %v", i+1, err)
		}
		if _, err := d.ExecContext(ctx, "INSERT INTO migrations(version) VALUES (?)", i+1); err != nil {
			t.Fatalf("registro versión %d: %v", i+1, err)
		}
	}
	// Y con datos preexistentes (la migración no debe romperlos).
	if _, err := d.ExecContext(ctx,
		"INSERT INTO users(user, pass_hash, role) VALUES ('admin','x','admin')"); err != nil {
		t.Fatalf("usuario: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO push_subscriptions(user_id, endpoint, p256dh, auth) VALUES ('admin','https://push.example.com/x','k','a')"); err != nil {
		t.Fatalf("suscripción previa: %v", err)
	}

	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("Migrate desde v5: %v", err)
	}

	for _, tabla := range []string{"notification_preferences", "notification_quiet_hours", "notification_queue"} {
		var n int
		if err := d.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", tabla).Scan(&n); err != nil {
			t.Fatalf("sqlite_master %s: %v", tabla, err)
		}
		if n != 1 {
			t.Errorf("tabla %s no existe tras migrar", tabla)
		}
	}
	var n int
	if err := d.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM pragma_table_info('push_subscriptions') WHERE name='origin'").Scan(&n); err != nil {
		t.Fatalf("pragma origin: %v", err)
	}
	if n != 1 {
		t.Error("columna push_subscriptions.origin no existe tras migrar")
	}
	// La fila preexistente conserva sus datos y cae al default de origin.
	var origin, endpoint string
	if err := d.QueryRowContext(ctx,
		"SELECT origin, endpoint FROM push_subscriptions").Scan(&origin, &endpoint); err != nil {
		t.Fatalf("select suscripción: %v", err)
	}
	if origin != "" || endpoint != "https://push.example.com/x" {
		t.Errorf("fila previa = (%q,%q), esperado ('',endpoint intacto)", origin, endpoint)
	}
	// Todas las versiones registradas; una segunda pasada no reaplica nada.
	var version int
	if err := d.QueryRowContext(ctx, "SELECT MAX(version) FROM migrations").Scan(&version); err != nil {
		t.Fatalf("max version: %v", err)
	}
	if version != len(migrations) {
		t.Errorf("versión = %d, esperado %d", version, len(migrations))
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("segunda pasada de Migrate: %v", err)
	}
}

// RollupSeriesToDaily (#205) agrega + purga en UNA transacción: si el proceso
// muere a mitad (modelado aquí como Rollback en vez de Commit — exactamente
// lo que SQLite hace con una transacción no confirmada tras un corte), la
// siguiente pasada arranca desde el estado previo intacto y agrega la
// muestra UNA sola vez, nunca dos.
func TestRollupSeriesToDailyEsAtomicoAnteCrashSimulado(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/rollup-atomico.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	oldTs := time.Now().UTC().Add(-40 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := d.ExecContext(ctx,
		"INSERT INTO series(source, ts, value) VALUES ('pool.tank.used', ?, 100)", oldTs); err != nil {
		t.Fatalf("insert cruda: %v", err)
	}

	// Modela el "crash": abre tx, hace el INSERT de agregación (misma SQL que
	// la función real) y en vez de Commit hace Rollback — lo que ocurre si el
	// proceso muere antes de confirmar; SQLite nunca persiste esa transacción.
	cutoff := "datetime('now', '-' || 30 || ' days')"
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin tx simulada: %v", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_daily (source, day, avg, min, max, count)
		SELECT source, substr(ts, 1, 10) AS day,
		       AVG(value), MIN(value), MAX(value), COUNT(*)
		FROM series
		WHERE ts < `+cutoff+`
		GROUP BY source, day
		ON CONFLICT(source, day) DO UPDATE SET
		  avg = (avg * count + excluded.avg * excluded.count) / (count + excluded.count),
		  min = MIN(min, excluded.min),
		  max = MAX(max, excluded.max),
		  count = count + excluded.count`); err != nil {
		t.Fatalf("insert rollup simulado: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback simulado: %v", err)
	}

	// Tras el "crash" (rollback), no quedó rastro: ni agregado ni purga.
	var nDaily, nRaw int
	d.QueryRow("SELECT COUNT(*) FROM series_daily WHERE source='pool.tank.used'").Scan(&nDaily)
	d.QueryRow("SELECT COUNT(*) FROM series WHERE source='pool.tank.used'").Scan(&nRaw)
	if nDaily != 0 || nRaw != 1 {
		t.Fatalf("tras crash simulado: series_daily=%d (esperado 0), series=%d (esperado 1)", nDaily, nRaw)
	}

	// El "reinicio" relanza el mantenimiento con la función real (ya con el fix).
	if _, err := RollupSeriesToDaily(ctx, d, 30); err != nil {
		t.Fatalf("RollupSeriesToDaily tras reinicio: %v", err)
	}

	var countFinal int
	if err := d.QueryRow("SELECT count FROM series_daily WHERE source='pool.tank.used'").
		Scan(&countFinal); err != nil {
		t.Fatalf("select final: %v", err)
	}
	if countFinal != 1 {
		t.Fatalf("count final = %d, esperado 1 (una sola muestra real, sin duplicar)", countFinal)
	}
	var rawFinal int
	d.QueryRow("SELECT COUNT(*) FROM series WHERE source='pool.tank.used'").Scan(&rawFinal)
	if rawFinal != 0 {
		t.Fatalf("crudas tras rollup real = %d, esperado 0 (ya agregada y purgada)", rawFinal)
	}
}

// Desde cero, las FK de las tablas nuevas referencian users(user) con cascada.
func TestTablasNuevasDesdeCero(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/nueva.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := Migrate(ctx, d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO users(user, pass_hash, role) VALUES ('admin','x','admin')"); err != nil {
		t.Fatalf("usuario: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO notification_preferences(user_id, tipo) VALUES ('admin','disk_temp')"); err != nil {
		t.Fatalf("insert preference: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO notification_quiet_hours(user_id, quiet_start, quiet_end) VALUES ('admin',22,8)"); err != nil {
		t.Fatalf("insert quiet hours: %v", err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO notification_queue(user_id, tipo, severity, datos_json) VALUES ('admin','disk_temp','warn','{}')"); err != nil {
		t.Fatalf("insert queue: %v", err)
	}
	// FK con cascada: borrar el usuario limpia sus filas.
	if _, err := d.ExecContext(ctx, "DELETE FROM users WHERE user='admin'"); err != nil {
		t.Fatalf("delete usuario: %v", err)
	}
	for _, tabla := range []string{"notification_preferences", "notification_quiet_hours", "notification_queue"} {
		var n int
		if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+tabla).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", tabla, err)
		}
		if n != 0 {
			t.Errorf("%s: %d filas huérfanas tras borrar el usuario", tabla, n)
		}
	}
}
