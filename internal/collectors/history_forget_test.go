package collectors

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"easyzfs/internal/executil"
	"easyzfs/internal/model"
)

// zpoolFalso - un 'zpool' en el PATH que vuelca el historial de un fichero.
func zpoolFalso(t *testing.T) (dir string, escribe func(cmd string)) {
	t.Helper()
	dir = t.TempDir()
	hist := filepath.Join(dir, "hist.txt")
	script := "#!/bin/sh\ncat '" + hist + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	sudo, hostns := executil.SudoEnabled(), executil.HostNSEnabled()
	executil.SetSudoForTest(false)
	executil.SetHostNSForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(sudo); executil.SetHostNSForTest(hostns) })
	return dir, func(cmd string) {
		out := "History for 'tank':\n2026-12-24.10:00:00 " + cmd + "\n"
		if err := os.WriteFile(hist, []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func ultimoComando(c *ZpoolCollector) string {
	h := c.History("tank")
	if len(h) == 0 {
		return ""
	}
	return h[0].Command
}

// #410: lo que hace la propia app sale al momento (sin esperar al TTL), y un
// pool recreado con el mismo nombre no enseña el historial del anterior.
func TestHistorialSeReleeTrasMutacionYConOtroGUID(t *testing.T) {
	dir, escribe := zpoolFalso(t)
	ctx := context.Background()
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, nil)
	c.pools = []model.Pool{{Name: "tank", GUID: "111"}}

	escribe("zpool create tank sdb")
	c.refreshHistory(ctx)
	if got := ultimoComando(c); got != "zpool create tank sdb" {
		t.Fatalf("primera lectura: %q", got)
	}

	// Sin marca, el TTL manda: no se relee.
	escribe("zfs snapshot tank@a")
	c.refreshHistory(ctx)
	if got := ultimoComando(c); got != "zpool create tank sdb" {
		t.Fatalf("releyó sin marca ni TTL vencido: %q", got)
	}

	// Mutación de la app sobre un dataset del pool: se relee ya.
	c.ForgetPoolHistory("tank")
	c.refreshHistory(ctx)
	if got := ultimoComando(c); got != "zfs snapshot tank@a" {
		t.Fatalf("tras ForgetPoolHistory: %q", got)
	}

	// Marca de "todos" (ruta sin pool): también.
	escribe("zfs create tank/b")
	c.ForgetPoolHistory("")
	c.refreshHistory(ctx)
	if got := ultimoComando(c); got != "zfs create tank/b" {
		t.Fatalf("tras ForgetPoolHistory(\"\"): %q", got)
	}

	// Pool recreado (otro GUID) y la relectura falla: el historial del
	// anterior desaparece igualmente.
	if err := os.Remove(filepath.Join(dir, "zpool")); err != nil {
		t.Fatal(err)
	}
	c.pools = []model.Pool{{Name: "tank", GUID: "222"}}
	c.refreshHistory(ctx)
	if got := ultimoComando(c); got != "" {
		t.Fatalf("el pool recreado enseña el historial del anterior: %q", got)
	}
}
