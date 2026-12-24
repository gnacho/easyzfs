package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"easyzfs/internal/db"
)

// Si la consulta falla, el historial responde 500 y no un 200 con la lista
// vacía, que se confundía con "no hay historial" (#219).
func TestHistorialDeActualizacionesConConsultaRotaDa500(t *testing.T) {
	d, err := db.Open(t.TempDir() + "/h.db")
	if err != nil {
		t.Fatal(err)
	}
	d.Close() // cualquier consulta falla
	s := &Server{db: d}
	rec := httptest.NewRecorder()
	s.getUpdateHistory(rec, httptest.NewRequest("GET", "/api/updates/history", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("código %d, esperaba 500: %s", rec.Code, rec.Body.String())
	}
}
