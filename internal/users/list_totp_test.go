package users

import (
	"context"
	"testing"
)

// La lista del admin dice quién tiene 2FA, para ofrecer el reset (#216).
func TestListDiceQuienTiene2FA(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	for _, n := range []string{"ana", "luis"} {
		if err := s.Create(ctx, n, "contraseña-larga", "user"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.TOTPActivate(ctx, "luis"); err != nil {
		t.Fatal(err)
	}
	tiene := func() map[string]bool {
		l, err := s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, u := range l {
			m[u.Name] = u.TOTPEnabled
		}
		return m
	}
	if m := tiene(); m["ana"] || !m["luis"] {
		t.Fatalf("antes del reset: %v", m)
	}
	if err := s.TOTPDisable(ctx, "luis"); err != nil {
		t.Fatal(err)
	}
	if m := tiene(); m["luis"] {
		t.Fatalf("tras el reset: %v", m)
	}
}
