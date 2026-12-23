package model

import (
	"testing"
	"time"
)

func TestAutoSnapOwner(t *testing.T) {
	casos := []struct {
		name string
		id   int64
		ok   bool
	}{
		{"easyzfs-auto-20261224-0000-j5", 5, true},
		{"easyzfs-auto-20261224-0000-j123", 123, true},
		{"easyzfs-auto-20261224-0000", 0, true}, // anterior a #395
		{"easyzfs-auto-20261224-0000-j0", 0, false},
		{"easyzfs-auto-20261224-0000-j05", 0, false},
		{"easyzfs-auto-20261224-0000-j", 0, false},
		{"easyzfs-auto-20261224-0000-j5-x", 0, false},
		{"easyzfs-auto-20261350-9999-j5", 0, false}, // fecha imposible
		{"easyzfs-auto-antes-de-migrar", 0, false},
		{"easyzfs-auto-20261224-0000-j99999999999999999999", 0, false},
	}
	for _, c := range casos {
		id, ok := AutoSnapOwner(c.name)
		if id != c.id || ok != c.ok {
			t.Errorf("AutoSnapOwner(%q) = (%d, %v), esperaba (%d, %v)", c.name, id, ok, c.id, c.ok)
		}
		if IsAutoSnapName(c.name) != c.ok {
			t.Errorf("IsAutoSnapName(%q) != %v", c.name, c.ok)
		}
	}
}

// Lo que crea el scheduler lo reconoce la poda como suyo, y dos jobs en el
// mismo minuto no generan el mismo nombre.
func TestAutoSnapNameIdaYVuelta(t *testing.T) {
	ts := time.Date(2026, 12, 24, 0, 0, 30, 0, time.Local)
	a, b := AutoSnapName(ts, 4), AutoSnapName(ts, 9)
	if a == b {
		t.Fatalf("mismo nombre para dos jobs: %q", a)
	}
	if id, ok := AutoSnapOwner(a); !ok || id != 4 {
		t.Errorf("%q -> (%d, %v)", a, id, ok)
	}
}
