package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #434: el interruptor de la UI es la marca .auto-update-off del directorio de
// actualización. Sin marca, activo: es el valor por defecto.
func TestAutoUpdateToggle(t *testing.T) {
	u := New("2.10.0", t.TempDir(), "")
	u.weeklyTimer = filepath.Join(t.TempDir(), "no-timer")

	a := u.AutoUpdateState()
	if a == nil || !a.Enabled || a.Installed || a.Last != nil {
		t.Fatalf("estado inicial = %+v, want enabled, sin timer, sin pasadas", a)
	}
	if err := u.SetAutoUpdate(false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.autoOffFile()); err != nil {
		t.Fatalf("desactivar no dejó la marca: %v", err)
	}
	if u.AutoUpdateState().Enabled {
		t.Fatal("desactivado y sigue enabled")
	}
	if err := u.SetAutoUpdate(true); err != nil {
		t.Fatal(err)
	}
	if !u.AutoUpdateState().Enabled {
		t.Fatal("reactivado y sigue disabled")
	}
	// Activar dos veces no es un error.
	if err := u.SetAutoUpdate(true); err != nil {
		t.Fatalf("activar sin marca: %v", err)
	}
}

func TestAutoUpdateInstalledYUltimaPasada(t *testing.T) {
	u := New("2.10.0", t.TempDir(), "")
	timer := filepath.Join(t.TempDir(), "easyzfs-update-weekly.timer")
	if err := os.WriteFile(timer, []byte("[Timer]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	u.weeklyTimer = timer
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		t.Fatal(err)
	}
	st := "at=2026-12-23T03:10:00Z\nresult=failed\nversion=2.10.1\ndetail=la versión nueva no arrancó; se volvió a 2.10.0\n"
	if err := os.WriteFile(u.autoStatusFile(), []byte(st), 0o640); err != nil {
		t.Fatal(err)
	}
	a := u.AutoUpdateState()
	if !a.Installed || a.Last == nil {
		t.Fatalf("estado = %+v", a)
	}
	want := AutoRun{At: "2026-12-23T03:10:00Z", Result: "failed", Version: "2.10.1", Detail: "la versión nueva no arrancó; se volvió a 2.10.0"}
	if *a.Last != want {
		t.Fatalf("last = %+v, want %+v", *a.Last, want)
	}
	if s := u.Status(); s.AutoUpdate == nil || s.AutoUpdate.Last == nil {
		t.Fatal("Status no lleva autoUpdate")
	}
}

// #434: .update-failed lo deja apply.sh tras el failback. Se enseña mientras
// la versión que corre no sea justo la que falló (si se instaló a mano después
// y arrancó, el aviso ya no es verdad).
func TestLastFailure(t *testing.T) {
	dir := t.TempDir()
	u := New("2.10.0", dir, "")
	if u.LastFailure() != nil {
		t.Fatal("sin fichero hay fallo")
	}
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.failedFile(), []byte("version=v2.10.1\nfrom=2.10.0\nat=2026-12-23T03:10:00Z\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	f := u.LastFailure()
	if f == nil || f.Version != "2.10.1" || f.From != "2.10.0" {
		t.Fatalf("fallo = %+v", f)
	}
	if s := u.Status(); s.UpdateFailed == nil || s.UpdateFailed.Version != "2.10.1" {
		t.Fatalf("Status.UpdateFailed = %+v", s.UpdateFailed)
	}
	if New("2.10.1", dir, "").LastFailure() != nil {
		t.Fatal("corriendo la versión que falló, se sigue avisando del fallo")
	}
}

// #434: la prueba de vida para apply.sh es la versión en .alive, escrita de
// forma atómica.
func TestMarkAlive(t *testing.T) {
	u := New("v2.10.0", t.TempDir(), "")
	u.MarkAlive()
	b, err := os.ReadFile(u.AliveFile())
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(b)) != "2.10.0" {
		t.Fatalf(".alive = %q", b)
	}
	if _, err := os.Stat(u.AliveFile() + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("quedó el temporal")
	}
	New("2.10.0", "", "").MarkAlive() // sin DATA_DIR: no hace nada ni revienta
}
