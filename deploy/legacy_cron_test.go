// legacy_cron_test.go — el instalador saca de /etc/cron.d los respaldos
// .easyzfs-bak que dejaban las versiones anteriores a #291 (#430).
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func lsNames(t *testing.T, dir string) string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range es {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestMigrateLegacyCronBackups(t *testing.T) {
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "run", "ok", "warn", "migrate_legacy_cron_backups")

	dir := t.TempDir()
	crond := filepath.Join(dir, "cron.d")
	dest := filepath.Join(dir, "lib", "cron-backups")
	if err := os.MkdirAll(crond, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"zfsutils-linux", "zfsutils-linux.easyzfs-bak", "zfs-tasks.easyzfs-bak", "sysstat"} {
		if err := os.WriteFile(filepath.Join(crond, n), []byte("0 0 * * * root "+n+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Una pasada anterior ya dejó una copia con ese nombre: no se pisa.
	if err := os.MkdirAll(dest, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "zfs-tasks.pre-291"), []byte("previa\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	script := "set -euo pipefail\nDRY_RUN=0\nSUDO=()\n" + funcs +
		"migrate_legacy_cron_backups \"$1\" \"$2\"\nmigrate_legacy_cron_backups \"$1\" \"$2\"\n"
	cmd := exec.Command("bash", "-c", script, "bash", crond, dest)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("migrate: %v\n%s", err, out)
	}

	if got, want := lsNames(t, crond), "sysstat,zfsutils-linux"; got != want {
		t.Fatalf("cron.d tras migrar = %s, want %s\n%s", got, want, out)
	}
	if got, want := lsNames(t, dest), "zfs-tasks.pre-291,zfs-tasks.pre-291.1,zfsutils-linux.pre-291"; got != want {
		t.Fatalf("destino = %s, want %s", got, want)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "zfs-tasks.pre-291")); string(b) != "previa\n" {
		t.Fatalf("se pisó la copia previa: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "zfsutils-linux.pre-291")); !strings.Contains(string(b), "zfsutils-linux.easyzfs-bak") {
		t.Fatalf("contenido movido inesperado: %q", b)
	}
}
