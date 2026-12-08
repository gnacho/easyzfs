// public_version_test.go - GET /api/public/version responde sin sesión y con
// el mínimo de campos; GET /api/version sigue exigiendo sesión.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/users"
)

// setupVersionServer levanta el Handler completo (con middleware de sesión) y
// una versión de prueba inyectada.
func setupVersionServer(t *testing.T) http.Handler {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	return NewServer(Deps{
		Cfg:     &config.Config{Mock: true},
		DB:      d,
		Auth:    auth.NewManager(d, secret, false),
		Users:   users.NewStore(d),
		Version: "9.9.9",
		Build:   "test-build",
	}).Handler()
}

func TestPublicVersionWithoutSession(t *testing.T) {
	h := setupVersionServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/public/version", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("código = %d, querido 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	want := map[string]any{"name": "EasyZFS", "version": "9.9.9"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("body = %v, querido %v (solo nombre y versión, nada más)", got, want)
	}
}

func TestVersionStillNeedsSession(t *testing.T) {
	h := setupVersionServer(t)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/version", nil))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/version sin sesión = %d, querido 401", rec.Code)
	}
}
