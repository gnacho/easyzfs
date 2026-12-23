// email_grupos_test.go — el email respeta los tipos de preferencia agrupados
// de los eventos ZFS (#454).
package alerts

import (
	"context"
	"testing"
)

func TestEmailRespetaGrupoDeEventosZFS(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	ctx := context.Background()
	if _, err := a.db.Exec(
		"INSERT INTO users(user, pass_hash, role, language, email) VALUES ('admin','x','admin','es','admin@example.com')"); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := a.db.Exec(
		"INSERT INTO notification_preferences(user_id, tipo, enabled, updated_at) VALUES ('admin','zfs_progress',0,datetime('now'))"); err != nil {
		t.Fatalf("insert pref: %v", err)
	}
	if a.emailTypeEnabled(ctx, "admin", "scrub_finish") {
		t.Error("scrub_finish con zfs_progress desactivado: email habilitado, esperado no")
	}
	if a.emailTypeEnabled(ctx, "admin", "resilver_finish") {
		t.Error("resilver_finish con zfs_progress desactivado: email habilitado, esperado no")
	}
	if !a.emailTypeEnabled(ctx, "admin", "zfs_io_delay") {
		t.Error("zfs_io_delay con su grupo activo: email deshabilitado, esperado sí")
	}
}
