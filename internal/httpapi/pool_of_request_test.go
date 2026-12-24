package httpapi

import (
	"net/http/httptest"
	"testing"
)

// El pool cuyo historial se marca tras una mutación (#410).
func TestPoolOfRequest(t *testing.T) {
	for _, tc := range []struct{ key, val, want string }{
		{"name", "tank", "tank"},
		{"name", "tank/data/sub", "tank"},
		{"full", "tank/data@snap", "tank"},
		{"full", "tank@snap", "tank"},
		{"", "", ""},
	} {
		r := httptest.NewRequest("POST", "/x", nil)
		if tc.key != "" {
			r.SetPathValue(tc.key, tc.val)
		}
		if got := poolOfRequest(r); got != tc.want {
			t.Errorf("%s=%q: %q, want %q", tc.key, tc.val, got, tc.want)
		}
	}
}

// Crear dataset o snapshot lleva el pool en el cuerpo: refreshCacheFor recibe
// poolOf(body) y no "" (que marcaría todos los pools).
func TestPoolOf(t *testing.T) {
	for in, want := range map[string]string{"tank": "tank", "tank/data": "tank", "tank/a@s": "tank", "tank#bm": "tank", "": ""} {
		if got := poolOf(in); got != want {
			t.Errorf("poolOf(%q) = %q, want %q", in, got, want)
		}
	}
}
