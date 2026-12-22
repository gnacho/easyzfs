package users

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"easyzfs/internal/db"
)

// TestListSessionCountRFC3339 — expires_at es RFC3339 y el contador comparaba
// contra datetime(): una sesión caducada hoy seguía contando como activa, y
// PurgeSessions tampoco la borraba hasta el día siguiente (#217).
func TestListSessionCountRFC3339(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "t.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx,
		"INSERT INTO users(user, pass_hash, role) VALUES ('bob','x','admin')"); err != nil {
		t.Fatal(err)
	}
	// Caducada hace una hora, pero dentro del mismo día natural que ahora.
	if _, err := d.ExecContext(ctx,
		"INSERT INTO sessions(token, user, expires_at) VALUES ('t1','bob',?)",
		time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	// Y una viva, para que el contador no pase por cero por accidente.
	if _, err := d.ExecContext(ctx,
		"INSERT INTO sessions(token, user, expires_at) VALUES ('t2','bob',?)",
		time.Now().UTC().Add(time.Hour).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	list, err := NewStore(d).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("got %d usuarios, want 1", len(list))
	}
	if list[0].Sessions != 1 {
		t.Errorf("sesiones activas = %d, want 1 (una viva, una caducada hace 1h)",
			list[0].Sessions)
	}
	if err := db.PurgeSessions(ctx, d); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := d.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != 1 {
		t.Errorf("tras PurgeSessions quedan %d sesiones, want 1", left)
	}
}
