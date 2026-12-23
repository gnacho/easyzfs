// grupos_test.go — los kinds de los eventos ZFS se gobiernan con tipos de
// preferencia agrupados (#454).
package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// Todo kind que el catálogo sabe componer tiene que poder desactivarse: o es
// un tipo de Tipos o pertenece a uno de sus grupos. Un evento nuevo sin esto
// vuelve a mandar push y email sin interruptor, que es justo #454.
func TestTodoKindDelCatalogoEsConfigurable(t *testing.T) {
	tipos := map[string]bool{}
	for _, tp := range Tipos {
		tipos[tp] = true
	}
	for kind := range catalogo["es"] {
		if kind == "generic" {
			continue
		}
		if !tipos[PrefTipo(kind)] {
			t.Errorf("kind %q no lo cubre ningún tipo de preferencia (PrefTipo = %q)", kind, PrefTipo(kind))
		}
	}
}

func TestPrefTipoAgrupaEventosZFS(t *testing.T) {
	casos := map[string]string{
		"zfs_checksum_error": "zfs_errors",
		"vdev_state":         "zfs_errors",
		"zfs_io_delay":       "zfs_io_delay",
		"scrub_finish":       "zfs_progress",
		"resilver_start":     "zfs_progress",
		"disk_temp":          "disk_temp", // sin grupo: el propio kind
	}
	for kind, want := range casos {
		if got := PrefTipo(kind); got != want {
			t.Errorf("PrefTipo(%q) = %q, esperado %q", kind, got, want)
		}
	}
}

// Grupo desactivado: sus kinds warn/info no se envían; un crit sí, porque las
// críticas atraviesan siempre las preferencias.
func TestGrupoDesactivadoNoEnviaSalvoCrit(t *testing.T) {
	var recibidas atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recibidas.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	d := nuevaBD(t)
	s := New(cfgConClaves(t), d, hubFalso{})
	ctx := context.Background()
	p256dh, auth := clavesSub(t)
	if err := s.Subscribe(ctx, "admin", srv.URL+"/push/grupos", p256dh, auth, "es", "", "test"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	for _, g := range []string{"zfs_progress", "zfs_errors"} {
		if err := s.SetPreference(ctx, "admin", g, false); err != nil {
			t.Fatalf("set preference %s: %v", g, err)
		}
	}

	s.Notify(ctx, Alert{Level: "info", Source: "zed.scrub_finish.tank", Target: "pools:tank",
		Kind: "scrub_finish", Params: map[string]any{"pool": "tank"}})
	s.Notify(ctx, Alert{Level: "warn", Source: "zed.io.tank.sda", Target: "disks:sda",
		Kind: "zfs_io_error", Params: map[string]any{"pool": "tank", "vdev": "sda"}})
	if n := recibidas.Load(); n != 0 {
		t.Fatalf("grupos desactivados: envíos = %d, esperado 0", n)
	}
	s.Notify(ctx, Alert{Level: "crit", Source: "zed.checksum.tank.sda", Target: "disks:sda",
		Kind: "zfs_checksum_error", Params: map[string]any{"pool": "tank", "vdev": "sda"}})
	if n := recibidas.Load(); n != 1 {
		t.Fatalf("crit con su grupo desactivado: envíos = %d, esperado 1", n)
	}
	// Un grupo activo (E/S lenta) envía.
	s.Notify(ctx, Alert{Level: "warn", Source: "zed.delay.tank.sda", Target: "disks:sda",
		Kind: "zfs_io_delay", Params: map[string]any{"pool": "tank", "vdev": "sda"}})
	if n := recibidas.Load(); n != 2 {
		t.Fatalf("grupo activo: envíos = %d, esperado 2", n)
	}
}
