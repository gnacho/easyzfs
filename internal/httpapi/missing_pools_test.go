// missing_pools_test.go — un pool exportado o destruido desde la app deja de
// avisarse, y solo se puede olvidar uno que 'zpool import' no ve.
package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/hub"
)

func missingServer(t *testing.T, importable []string) *Server {
	t.Helper()
	s, _ := refreshServer(t)
	s.alerter = alerts.New(s.db, hub.NewHub(), nil)
	s.alerter.SetPoolMissingAfter(time.Minute)
	s.alerter.SetImportable(func(context.Context) ([]string, error) { return importable, nil })
	stale := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	for _, name := range []string{"exportado", "destruido"} {
		if _, err := s.db.Exec(
			"INSERT INTO known_pools(name, first_seen_at, last_seen_at) VALUES(?,?,?)",
			name, stale, stale); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func missingNames(t *testing.T, s *Server) []string {
	t.Helper()
	m, err := s.alerter.MissingPools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, mp := range m {
		names = append(names, mp.Name)
	}
	return names
}

func TestExportFromTheAppForgetsThePool(t *testing.T) {
	fakeZFS(t, "0")
	s := missingServer(t, []string{"exportado"})
	req := httptest.NewRequest("POST", "/api/pools/exportado/export",
		strings.NewReader(`{"confirm":"exportado","destroy":true}`))
	req.SetPathValue("name", "exportado")
	rec := httptest.NewRecorder()
	s.exportPool(rec, req)
	if rec.Code != 202 {
		t.Fatalf("exportPool: %d %s", rec.Code, rec.Body.String())
	}
	if got := missingNames(t, s); len(got) != 1 || got[0] != "destruido" {
		t.Fatalf("pools que faltan = %v, esperado solo destruido", got)
	}
}

func TestForgetMissingPool(t *testing.T) {
	s := missingServer(t, []string{"exportado"})

	forget := func(name string) int {
		req := httptest.NewRequest("DELETE", "/api/pools/missing/"+name, nil)
		req.SetPathValue("name", name)
		rec := httptest.NewRecorder()
		s.forgetMissingPool(rec, req)
		return rec.Code
	}
	if code := forget("exportado"); code != 409 {
		t.Fatalf("olvidar un pool importable: %d, esperado 409", code)
	}
	if code := forget("otro"); code != 404 {
		t.Fatalf("olvidar un pool desconocido: %d, esperado 404", code)
	}
	if code := forget("destruido"); code != 204 {
		t.Fatalf("olvidar un pool que ya no existe: %d, esperado 204", code)
	}
	if got := missingNames(t, s); len(got) != 1 || got[0] != "exportado" {
		t.Fatalf("pools que faltan = %v, esperado solo exportado", got)
	}
}
