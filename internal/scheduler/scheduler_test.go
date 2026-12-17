// scheduler_test.go — tipos de job admitidos y despacho de execute.
package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
)

func TestValidTiposIncluyeTrim(t *testing.T) {
	for _, tipo := range []string{"snapshot", "scrub", "trim", "smart_short", "smart_long"} {
		if !ValidTipos[tipo] {
			t.Errorf("ValidTipos[%q] = false, esperaba true", tipo)
		}
	}
	if ValidTipos["poweroff"] || ValidTipos[""] {
		t.Error("ValidTipos admite tipos que no debería")
	}
}

// TestExecuteTrim — un job tipo trim despacha 'zpool trim <pool>'.
func TestExecuteTrim(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zpool-args.log")
	zpool := "#!/bin/sh\necho \"$@\" >> " + logFile + "\nexit 0\n"
	sudo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"
	for name, body := range map[string]string{"zpool": zpool, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}

	s := &Scheduler{actions: actions.NewService(d)}
	if err := s.execute(context.Background(), Job{Tipo: "trim", Target: "ssd"}); err != nil {
		t.Fatalf("execute(trim): %v", err)
	}
	out, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("el fake zpool no registró la llamada: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "trim ssd" {
		t.Fatalf("args de zpool = %q, esperaba %q", got, "trim ssd")
	}

	// Target inválido: error tipado de actions (nombre inválido).
	err = s.execute(context.Background(), Job{Tipo: "trim", Target: "bad name"})
	if !errors.Is(err, actions.ErrInvalidName) {
		t.Fatalf("execute(trim, nombre inválido) = %v, esperaba ErrInvalidName", err)
	}

	// Tipo desconocido sigue siendo error.
	if err := s.execute(context.Background(), Job{Tipo: "desconocido", Target: "x"}); err == nil {
		t.Fatal("execute(tipo desconocido) no devolvió error")
	}
}

// TestRunJobRefreshesBeforeFinished — los jobs que cambian pools/snapshots
// refrescan la caché ANTES de publicar job.finished (la UI relee al recibirlo);
// los SMART no la refrescan.
func TestRunJobRefreshesBeforeFinished(t *testing.T) {
	dir := t.TempDir()
	zpool := "#!/bin/sh\nexit 0\n"
	sudo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"
	for name, body := range map[string]string{"zpool": zpool, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}

	h := hub.NewHub()
	events := h.Subscribe("")
	s := New(NewStore(d), actions.NewService(d), h, nil)
	refreshed := 0
	s.SetRefresher(func(ctx context.Context) {
		if _, ok := ctx.Deadline(); !ok {
			t.Error("el refresco debería tener plazo")
		}
		if len(events) != 0 {
			t.Error("job.finished se publicó antes del refresco")
		}
		refreshed++
	})

	s.runJob(context.Background(), Job{Tipo: "trim", Target: "ssd"})
	if refreshed != 1 {
		t.Fatalf("trim: esperaba 1 refresco, hubo %d", refreshed)
	}
	if ev := <-events; ev.Name != "job.finished" {
		t.Fatalf("evento inesperado %q", ev.Name)
	}

	s.runJob(context.Background(), Job{Tipo: "smart_short", Target: "sdz"})
	<-events
	if refreshed != 1 {
		t.Fatalf("smart_short no debería refrescar la caché (refrescos=%d)", refreshed)
	}

	// Sin nadie con la UI abierta el job no espera al refresco.
	h.Unsubscribe(events)
	s.runJob(context.Background(), Job{Tipo: "trim", Target: "ssd"})
	if refreshed != 1 {
		t.Fatalf("sin suscriptores no debería refrescar (refrescos=%d)", refreshed)
	}
}
