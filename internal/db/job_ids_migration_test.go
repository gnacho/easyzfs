package db

import (
	"context"
	"database/sql"
	"testing"
)

// baseV28 — base como la deja la versión anterior (28 migraciones), con las
// filas que escribía: jobs con historial, alertas y auditoría.
func baseV28(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/v28.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	completas := migrations
	migrations = completas[:28]
	err = Migrate(ctx, d)
	migrations = completas
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func ejecuta(t *testing.T, d *sql.DB, q string, args ...any) int64 {
	t.Helper()
	r, err := d.Exec(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	id, _ := r.LastInsertId()
	return id
}

func volcado(t *testing.T, d *sql.DB, q string) string {
	t.Helper()
	var s sql.NullString
	if err := d.QueryRow(q).Scan(&s); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return s.String
}

const (
	insJob  = "INSERT INTO jobs(tipo, target, schedule, retention) VALUES ('snapshot','tank/datos','daily@03:00','1y')"
	insRepl = "INSERT INTO replication_jobs(source, dest_type, dest_dataset, schedule) VALUES ('tank/a','local','bak/a','daily@03:00')"
)

// Una base de la versión anterior conserva sus jobs, con id y todos los
// campos, y lo que los referencia por id.
func TestMigracionConservaLosJobs(t *testing.T) {
	d := baseV28(t)
	ejecuta(t, d, "INSERT INTO jobs(id, tipo, target, schedule, retention, enabled, last_run, last_result, created_at) VALUES "+
		"(2,'snapshot','tank/datos','daily@03:00','1y',0,'2026-12-01T03:00:00Z','ok','2026-01-02 03:04:05'),"+
		"(5,'scrub','tank','weekly:sun@03:00',NULL,1,NULL,NULL,'2026-02-02 03:04:05')")
	ejecuta(t, d, "INSERT INTO replication_jobs(id, source, dest_type, dest_dataset, host, user, port, raw, force_full, schedule, enabled, last_bookmark, last_run, last_ok, last_error, created_at, retention) "+
		"VALUES (3,'tank/a','ssh','bak/a','h','u',2222,1,1,'daily@03:00',0,'ezrepl-20261201-030000-j3','2026-12-01T03:00:00Z',0,'fallo','2026-01-02 03:04:05','6m')")
	ejecuta(t, d, "INSERT INTO job_history(ts, job_id, tipo, target, ok) VALUES ('2026-12-01T03:00:00Z',2,'snapshot','tank/datos',1)")
	ejecuta(t, d, "INSERT INTO alerts(ts, level, source, message, kind) VALUES ('2026-12-01T03:00:00Z','warn','repl:3','x','job_failed')")
	const jobs = "SELECT group_concat(json_array(id,tipo,target,schedule,retention,enabled,last_run,last_result,created_at)) FROM jobs"
	const repl = "SELECT group_concat(json_array(id,source,dest_type,dest_dataset,host,user,port,raw,force_full,schedule,enabled,last_bookmark,last_run,last_ok,last_error,created_at,retention)) FROM replication_jobs"
	const refs = "SELECT (SELECT COUNT(*) FROM job_history h JOIN jobs j ON j.id=h.job_id) || '/' || (SELECT COUNT(*) FROM alerts a JOIN replication_jobs r ON a.source='repl:'||r.id)"
	antesJ, antesR := volcado(t, d, jobs), volcado(t, d, repl)

	if err := Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if got := volcado(t, d, jobs); got != antesJ {
		t.Errorf("jobs:\n antes   %s\n después %s", antesJ, got)
	}
	if got := volcado(t, d, repl); got != antesR {
		t.Errorf("replication_jobs:\n antes   %s\n después %s", antesR, got)
	}
	if got := volcado(t, d, refs); got != "1/1" {
		t.Errorf("referencias por id tras migrar: %s, esperaba 1/1", got)
	}
	if got := volcado(t, d, "PRAGMA integrity_check"); got != "ok" {
		t.Errorf("integrity_check: %s", got)
	}
}

// Un job borrado ANTES de migrar dejó snapshots con su id en el nombre: su id
// tampoco se puede volver a dar. El rastro está en el historial, en la
// auditoría o en las alertas.
func TestMigracionNoReutilizaIdsBorradosAntes(t *testing.T) {
	rastros := map[string]string{
		"historial": "INSERT INTO job_history(ts, job_id, tipo, target, ok) VALUES ('x',9,'snapshot','tank/datos',1)",
		"alta":      `INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','job.create','tank/datos','{"id":9,"tipo":"snapshot"}',0)`,
		"baja":      `INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','job.delete','tank/datos','{"id":9}',0)`,
		"cambio":    `INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','job.patch','9','{"enabled":true}',0)`,
		"alerta":    "INSERT INTO alerts(ts, level, source, message) VALUES ('x','warn','job:9','m')",
	}
	for nombre, q := range rastros {
		t.Run(nombre, func(t *testing.T) {
			d := baseV28(t)
			ejecuta(t, d, insJob)
			ejecuta(t, d, q)
			// Detalles que no son JSON o no llevan id no rompen la migración.
			ejecuta(t, d, "INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','job.delete','t','no json',0),('x','job.create','t',NULL,0)")
			if err := Migrate(context.Background(), d); err != nil {
				t.Fatal(err)
			}
			if id := ejecuta(t, d, insJob); id <= 9 {
				t.Errorf("el job nuevo recibe el id %d, ya usado por uno borrado", id)
			}
		})
	}
	for nombre, q := range map[string]string{
		"alta replicación":      `INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','replication.create','t','{"id":9}',0)`,
		"baja replicación":      `INSERT INTO audit_log(ts, action, target, detail, confirmed) VALUES ('x','replication.delete','t','{"id":9}',0)`,
		"historial replicación": "INSERT INTO job_history(ts, job_id, tipo, target, ok) VALUES ('x',9,'replication','t',1)",
	} {
		t.Run(nombre, func(t *testing.T) {
			d := baseV28(t)
			ejecuta(t, d, q)
			if err := Migrate(context.Background(), d); err != nil {
				t.Fatal(err)
			}
			if id := ejecuta(t, d, insRepl); id <= 9 {
				t.Errorf("la replicación nueva recibe el id %d, ya usado por una borrada", id)
			}
		})
	}
}

// Y desde ahora, el id del último job borrado no vuelve, ni vaciando la tabla.
func TestLosIdsDeJobNoSeReutilizan(t *testing.T) {
	d, err := Open(t.TempDir() + "/nueva.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	for tabla, ins := range map[string]string{"jobs": insJob, "replication_jobs": insRepl} {
		viejo := ejecuta(t, d, ins)
		if viejo != 1 {
			t.Errorf("%s: el primer id es %d en una base nueva", tabla, viejo)
		}
		ejecuta(t, d, "DELETE FROM "+tabla)
		if nuevo := ejecuta(t, d, ins); nuevo <= viejo {
			t.Errorf("%s: id %d reutilizado (anterior %d)", tabla, nuevo, viejo)
		}
	}
}
