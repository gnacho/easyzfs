package db

import (
	"context"
	"testing"
)

// v28 (#368): las alertas reconocidas antes del cambio quedan despejadas, para
// que un ack viejo no silencie la próxima vez que la condición aparezca. Las
// activas no se tocan.
func TestMigracionDespejaLasReconocidasAntiguas(t *testing.T) {
	ctx := context.Background()
	d, err := Open(t.TempDir() + "/v27.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i, m := range migrations[:27] {
		if _, err := d.ExecContext(ctx, m); err != nil {
			t.Fatalf("migración %d: %v", i+1, err)
		}
		if _, err := d.ExecContext(ctx, "INSERT INTO migrations(version) VALUES (?)", i+1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.ExecContext(ctx, `INSERT INTO alerts(ts, level, source, target, message, meta, kind, acked_at) VALUES
		('2026-12-01T10:00:00Z','crit','pool.tank','pools:tank','m','','pool_status','2026-12-01T11:00:00Z'),
		('2026-12-02T10:00:00Z','warn','disk.sda','disks:sda','m','','disk_temp',NULL)`); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	var acked, active string
	if err := d.QueryRowContext(ctx, "SELECT COALESCE(cleared_at,'') FROM alerts WHERE kind='pool_status'").Scan(&acked); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRowContext(ctx, "SELECT COALESCE(cleared_at,'') FROM alerts WHERE kind='disk_temp'").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if acked != "2026-12-01T11:00:00Z" || active != "" {
		t.Fatalf("reconocida cleared_at=%q (esperaba la del ack), activa=%q (esperaba vacía)", acked, active)
	}
}
