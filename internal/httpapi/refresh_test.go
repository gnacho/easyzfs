// refresh_test.go — las mutaciones esperan a que el colector refresque la
// caché antes de responder (la UI relee la lista nada más recibir la respuesta).
package httpapi

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/actions"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
)

// refreshSpy — caché falsa que anota las llamadas a Refresh/RefreshSoon.
type refreshSpy struct {
	fakePoolCache
	refreshed   int
	soon        int
	hadDeadline bool
}

func (r *refreshSpy) Refresh(ctx context.Context) {
	r.refreshed++
	_, r.hadDeadline = ctx.Deadline()
}

func (r *refreshSpy) RefreshSoon() { r.soon++ }

// fakeZFS pone en PATH un zfs/zpool falsos que terminan con exitCode y un
// sudo que solo ejecuta el comando (executil antepone 'sudo -n' sin root).
func fakeZFS(t *testing.T, exitCode string) {
	t.Helper()
	dir := t.TempDir()
	bins := map[string]string{
		"zfs":   "#!/bin/sh\necho 'fallo simulado' >&2\nexit " + exitCode + "\n",
		"zpool": "#!/bin/sh\necho 'fallo simulado' >&2\nexit " + exitCode + "\n",
		"sudo":  "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n",
	}
	for name, body := range bins {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func refreshServer(t *testing.T) (*Server, *refreshSpy) {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	spy := &refreshSpy{}
	return &Server{cfg: &config.Config{}, db: d, act: actions.NewService(d), pools: spy}, spy
}

func TestCreateDatasetWaitsForRefresh(t *testing.T) {
	fakeZFS(t, "0")
	s, spy := refreshServer(t)
	req := httptest.NewRequest("POST", "/api/datasets",
		strings.NewReader(`{"pool":"tank","name":"nuevo"}`))
	rec := httptest.NewRecorder()
	s.createDataset(rec, req)
	if rec.Code != 201 {
		t.Fatalf("createDataset: %d %s", rec.Code, rec.Body.String())
	}
	if spy.refreshed != 1 || !spy.hadDeadline {
		t.Fatalf("esperaba un Refresh con plazo antes de responder (refreshed=%d deadline=%v)",
			spy.refreshed, spy.hadDeadline)
	}
}

func TestCreatePoolWaitsForRefresh(t *testing.T) {
	fakeZFS(t, "0")
	s, spy := refreshServer(t)
	s.disks = fakeDiskCache{}
	req := httptest.NewRequest("POST", "/api/pools",
		strings.NewReader(`{"name":"nuevo","topo":"stripe","disks":["sdx"],"confirm":"nuevo"}`))
	rec := httptest.NewRecorder()
	s.createPool(rec, req)
	if rec.Code != 202 {
		t.Fatalf("createPool: %d %s", rec.Code, rec.Body.String())
	}
	if spy.refreshed != 1 {
		t.Fatalf("esperaba un Refresh antes de responder, hubo %d", spy.refreshed)
	}
}

func TestFailedMutationDoesNotWaitForRefresh(t *testing.T) {
	fakeZFS(t, "1")
	s, spy := refreshServer(t)
	req := httptest.NewRequest("POST", "/api/datasets",
		strings.NewReader(`{"pool":"tank","name":"nuevo"}`))
	rec := httptest.NewRecorder()
	s.createDataset(rec, req)
	if rec.Code < 400 {
		t.Fatalf("esperaba error con zfs fallando, got %d", rec.Code)
	}
	if spy.refreshed != 0 {
		t.Fatalf("una mutación fallida no debe esperar la recolecta (refreshed=%d)", spy.refreshed)
	}
}
