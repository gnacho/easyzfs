package httpapi

import (
	"strings"
	"testing"
)

// #378: con una sesión (robada) no se puede quitar el 2FA ni sacarse códigos
// de recuperación sin el segundo factor.

func TestConfigurarEl2FAConElActivoNoLoApaga(t *testing.T) {
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	h := setup2FAServer(t)
	cookie := loginOK(t, h)
	enable2FA(t, h, cookie)

	if rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/setup", `{}`); rec.Code != 409 {
		t.Fatalf("setup con 2FA activo: %d %s, esperaba 409 already_enabled", rec.Code, rec.Body.String())
	}
	if st := do2FAReq(t, h, cookie, "GET", "/api/me/2fa", ""); !strings.Contains(st.Body.String(), `"enabled":true`) {
		t.Fatalf("el 2FA se apagó: %s", st.Body.String())
	}
	if rec, _ := loginReal(t, h, `{"user":"admin","password":"password123"}`); !strings.Contains(rec.Body.String(), `"twofa_required":true`) {
		t.Fatalf("login sin segundo factor: %s", rec.Body.String())
	}
}

func TestRegenerarCodigosSinElSegundoFactorSeRechaza(t *testing.T) {
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	h := setup2FAServer(t)
	cookie := loginOK(t, h)
	secret := enable2FA(t, h, cookie)
	antes := recoveryCodes(t, do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{"code":"`+codigoSiguiente(t, secret)+`"}`))

	for _, body := range []string{`{}`, `{"code":"000000"}`, `{"code":"no-es-un-codigo"}`} {
		if rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", body); rec.Code != 401 {
			t.Errorf("recovery con %s: %d %s, esperaba 401", body, rec.Code, rec.Body.String())
		}
	}
	// Los códigos de antes siguen valiendo: no se regeneraron.
	if rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"`+antes[0]+`"}`); rec.Code != 204 {
		t.Fatalf("un código previo dio %d: se regeneraron igualmente (%s)", rec.Code, rec.Body.String())
	}
}

func TestProbarCodigosParaQuitarEl2FATieneLimite(t *testing.T) {
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	h := setup2FAServer(t)
	cookie := loginOK(t, h)
	enable2FA(t, h, cookie)

	var ultimo int
	for i := 0; i < loginMaxPerMinute+1; i++ {
		ultimo = do2FAReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"000000"}`).Code
	}
	if ultimo != 429 {
		t.Fatalf("intento %d: %d, esperaba 429", loginMaxPerMinute+1, ultimo)
	}
	// Clave aparte: el usuario legítimo sigue pudiendo entrar.
	if rec, _ := loginReal(t, h, `{"user":"admin","password":"password123"}`); rec.Code != 200 {
		t.Fatalf("login bloqueado por los fallos de gestión del 2FA: %d %s", rec.Code, rec.Body.String())
	}
}
