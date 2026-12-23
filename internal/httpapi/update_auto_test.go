// update_auto_test.go - PUT /api/update/auto (#434): interruptor del
// auto-update semanal. Solo admin, exige enabled y devuelve el estado.
package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func putAuto(t *testing.T, h http.Handler, c *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/update/auto", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if c != nil {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestPutUpdateAuto(t *testing.T) {
	h, c := setupUpdateServer(t)

	if rr := putAuto(t, h, nil, `{"enabled":false}`); rr.Code != http.StatusUnauthorized {
		t.Fatalf("sin sesión = %d, want 401", rr.Code)
	}
	if rr := putAuto(t, h, c, `{}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("sin enabled = %d, want 400", rr.Code)
	}

	for _, want := range []bool{false, true} {
		body := `{"enabled":false}`
		if want {
			body = `{"enabled":true}`
		}
		rr := putAuto(t, h, c, body)
		if rr.Code != http.StatusOK {
			t.Fatalf("enabled=%v = %d %s", want, rr.Code, rr.Body)
		}
		var got struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Enabled != want {
			t.Fatalf("respuesta enabled=%v, want %v", got.Enabled, want)
		}

		req := httptest.NewRequest(http.MethodGet, "/api/update/status", nil)
		req.AddCookie(c)
		st := httptest.NewRecorder()
		h.ServeHTTP(st, req)
		var status struct {
			AutoUpdate *struct {
				Enabled bool `json:"enabled"`
			} `json:"autoUpdate"`
		}
		if err := json.Unmarshal(st.Body.Bytes(), &status); err != nil || status.AutoUpdate == nil {
			t.Fatalf("status sin autoUpdate: %v %s", err, st.Body)
		}
		if status.AutoUpdate.Enabled != want {
			t.Fatalf("status enabled=%v, want %v", status.AutoUpdate.Enabled, want)
		}
	}
}
