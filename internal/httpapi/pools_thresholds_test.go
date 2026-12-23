package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"easyzfs/internal/db"
	"easyzfs/internal/model"
	"easyzfs/internal/settings"
)

// GET /api/pools lleva los umbrales de capacidad de Ajustes, para que la barra
// de uso cambie de color donde saltan las alertas y no en un 80/90 fijo (#453).
func TestListPoolsLlevaLosUmbralesDeCapacidad(t *testing.T) {
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	cfg, err := st.Load(context.Background())
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	cfg.CapWarnPct, cfg.CapCritPct = 70, 85
	if err := st.Save(context.Background(), cfg); err != nil {
		t.Fatalf("save: %v", err)
	}

	s, _, _ := tempServer()
	s.settings = st
	rec := httptest.NewRecorder()
	s.listPools(rec, httptest.NewRequest("GET", "/api/pools", nil))
	var pools []model.Pool
	if err := json.Unmarshal(rec.Body.Bytes(), &pools); err != nil {
		t.Fatalf("json: %v (%s)", err, rec.Body.String())
	}
	if len(pools) != 1 || pools[0].CapWarnPct != 70 || pools[0].CapCritPct != 85 {
		t.Fatalf("umbrales = %+v, esperaba 70/85", pools)
	}

	// Sin ajustes (arnés mínimo) no falla: los campos se omiten y la vista usa 80/90.
	s.settings = nil
	rec = httptest.NewRecorder()
	s.listPools(rec, httptest.NewRequest("GET", "/api/pools", nil))
	if rec.Code != 200 {
		t.Fatalf("sin ajustes: código %d", rec.Code)
	}
}
