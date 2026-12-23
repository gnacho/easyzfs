package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// #382: cambiar la propia contraseña queda en Actividad, como cuando lo hace
// un admin.
func TestCambiarLaPropiaContrasenaQuedaEnLaActividad(t *testing.T) {
	h, cookie, d := servidorAuditoria(t)
	w := doReq(t, h, cookie, "POST", "/api/me/password", `{"current":"adminpass-largo","new":"otra-clave-bastante-larga-9"}`)
	if w.Code != http.StatusNoContent {
		t.Fatalf("cambio %d: %s", w.Code, w.Body.String())
	}
	if got := strings.Join(entradas(t, d), "\n"); got != "user.password admin admin" {
		t.Errorf("audit_log: %q", got)
	}
}

// #382: la contraseña actual no se puede probar sin límite desde una sesión,
// y los fallos aquí no bloquean el login.
func TestProbarLaContrasenaActualTieneLimite(t *testing.T) {
	h, cookie, _ := servidorAuditoria(t)
	var ultimo int
	for i := 0; i < loginMaxPerMinute+1; i++ {
		// do2FAReq: misma IP (127.0.0.1) que loginReal, para que una clave
		// compartida con el login se notara.
		ultimo = do2FAReq(t, h, cookie, "POST", "/api/me/password", `{"current":"no-es-esta","new":"otra-clave-bastante-larga-9"}`).Code
	}
	if ultimo != http.StatusTooManyRequests {
		t.Fatalf("intento %d: %d, esperaba 429", loginMaxPerMinute+1, ultimo)
	}
	if w, _ := loginReal(t, h, `{"user":"admin","password":"adminpass-largo"}`); w.Code != http.StatusOK {
		t.Fatalf("login bloqueado por los fallos del cambio de contraseña: %d %s", w.Code, w.Body.String())
	}
}
