// recovery_method_test.go — #345: regenerar los recovery codes DESTRUYE los
// diez anteriores, así que no puede ser un GET. El GET se colaba por el único
// hueco de la defensa CSRF de la casa (csrfGuard exime GET por diseño, y el
// SameSite=Lax de la cookie también, porque Lax permite la navegación de nivel
// superior con método seguro), de modo que seguir un enlace bastaba para dejar
// al usuario con diez códigos que nunca ha visto.
package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/users"
)

// servidorRecovery — como setup2FAServer pero con el modo demo configurable,
// que es lo que hace falta para comprobar el demoGuard.
func servidorRecovery(t *testing.T, demo bool) http.Handler {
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
	us := users.NewStore(d)
	if err := us.Create(context.Background(), "admin", "password123", "admin"); err != nil {
		t.Fatalf("create: %v", err)
	}
	srv := NewServer(Deps{
		Cfg:   &config.Config{Mock: true, Demo: demo},
		DB:    d,
		Auth:  auth.NewManager(d, secret, false),
		Users: us,
	})
	return srv.Handler()
}

// recoveryCodes extrae los códigos de la respuesta.
func recoveryCodes(t *testing.T, rec *httptest.ResponseRecorder) []string {
	t.Helper()
	var m struct {
		Codes []string `json:"codes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("cuerpo %q: %v", rec.Body.String(), err)
	}
	if len(m.Codes) != 10 {
		t.Fatalf("se esperaban 10 códigos, llegaron %d", len(m.Codes))
	}
	return m.Codes
}

// conOrigen hace una petición con cabecera Origin ajena, que es lo que un sitio
// de terceros manda al navegar o al enviar un formulario.
func conOrigen(t *testing.T, h http.Handler, c *http.Cookie, metodo, ruta string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(metodo, ruta, nil)
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Origin", "https://sitio-del-atacante.example")
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// Lo primero: la operación sigue siendo destructiva. Si algún día dejara de
// serlo, el resto de este fichero sobra, y conviene enterarse por un test y no
// por sorpresa.
func TestRegenerarRecoveryCodesInvalidaLosAnteriores(t *testing.T) {
	h := servidorRecovery(t, false)
	cookie := loginOK(t, h)
	secret := enable2FA(t, h, cookie)

	viejos := recoveryCodes(t, do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{"code":"`+codigoSiguiente(t, secret)+`"}`))
	nuevos := recoveryCodes(t, do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{"code":"`+viejos[0]+`"}`))
	if viejos[0] == nuevos[0] {
		t.Fatal("la segunda regeneración devolvió los mismos códigos: no se están regenerando")
	}

	// Un código de la primera tanda ya no vale para nada.
	rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"`+viejos[0]+`"}`)
	if rec.Code == http.StatusNoContent {
		t.Error("un código de la tanda vieja seguía siendo válido tras regenerar: " +
			"la regeneración tiene que invalidar los anteriores")
	}
}

// El fondo del asunto: una operación que destruye los diez códigos no puede
// alcanzarse con un método seguro. Si vuelve a ser GET, basta con que el
// usuario siga un enlace -o con que un prefetch del navegador lo siga por él-
// para que se quede sin su vía de recuperación, y sin enterarse.
func TestRegenerarRecoveryCodesNoSeHaceConUnMetodoSeguro(t *testing.T) {
	h := servidorRecovery(t, false)
	cookie := loginOK(t, h)
	secret := enable2FA(t, h, cookie)

	antes := recoveryCodes(t, do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{"code":"`+codigoSiguiente(t, secret)+`"}`))

	for _, metodo := range []string{"GET", "HEAD"} {
		rec := do2FAReq(t, h, cookie, metodo, "/api/me/2fa/recovery", "")
		if rec.Code == http.StatusOK {
			t.Errorf("%s /api/me/2fa/recovery devolvió 200: una operación destructiva "+
				"alcanzable con un método seguro se dispara siguiendo un enlace", metodo)
		}
	}

	// Y, sobre todo, que no haya destruido nada por el camino.
	rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"`+antes[0]+`"}`)
	if rec.Code != http.StatusNoContent {
		t.Errorf("tras los intentos con métodos seguros, un código válido dio HTTP %d: "+
			"los códigos se destruyeron igual (%s)", rec.Code, rec.Body.String())
	}
}

// Con el método correcto, el csrfGuard sí tiene algo que hacer: un POST desde
// otro origen se rechaza. Es la comprobación de que el cambio de método mete de
// verdad la operación detrás del guard, no solo de que el GET ya no existe.
func TestRegenerarRecoveryCodesDesdeOtroOrigenSeRechaza(t *testing.T) {
	t.Setenv("CSRF_CHECK", "1")
	h := servidorRecovery(t, false)
	cookie := loginOK(t, h)
	secret := enable2FA(t, h, cookie)

	antes := recoveryCodes(t, do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{"code":"`+codigoSiguiente(t, secret)+`"}`))

	rec := conOrigen(t, h, cookie, "POST", "/api/me/2fa/recovery")
	if rec.Code != http.StatusForbidden {
		t.Errorf("POST con Origin ajeno devolvió HTTP %d, se esperaba 403: la operación "+
			"no está detrás del csrfGuard (%s)", rec.Code, rec.Body.String())
	}

	rec = do2FAReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"`+antes[0]+`"}`)
	if rec.Code != http.StatusNoContent {
		t.Errorf("el intento desde otro origen destruyó los códigos igual: código válido -> HTTP %d",
			rec.Code)
	}
}

// Y el demoGuard, que también exime los métodos seguros: con el GET, una demo
// con 2FA activo habría dejado regenerar códigos a cualquiera.
//
// Aquí hay que mirar el CÓDIGO DE ERROR y no solo que no sea 200: en modo demo
// el 2FA no se puede activar (el POST de setup lo frena el propio guard), así
// que el handler respondería 400 not_enabled aunque el guard lo dejase pasar.
// Exigir 403 demo_mode es lo que distingue "lo paró el guard" de "no había nada
// que parar", que es justo la diferencia que este test tiene que vigilar.
func TestEnModoDemoNoSeRegeneranRecoveryCodes(t *testing.T) {
	h := servidorRecovery(t, true)
	cookie := loginOK(t, h)
	rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("en modo demo, POST /api/me/2fa/recovery devolvió HTTP %d, se esperaba 403 (%s)",
			rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "demo_mode") {
		t.Errorf("la respuesta no viene del demoGuard: %s", rec.Body.String())
	}
}

// Sin 2FA activo no se pueden sembrar recovery codes. Importa porque los
// códigos se guardan aparte del secreto TOTP: si se pudieran crear antes de
// activar el segundo factor, quien tuviera un rato de acceso a la sesión
// dejaría preparada una llave que seguiría valiendo cuando el usuario activase
// el 2FA después.
//
// La defensa está repartida en dos sitios que se tapan mutuamente: este
// chequeo, y el ClearRecoveryCodes que my2FAConfirm hace al activar. Por eso
// una mutación que quite solo uno de los dos no la caza ningún test; este
// afirma la regla observable, que es lo que sí se puede vigilar.
func TestSin2FAActivoNoSeGeneranRecoveryCodes(t *testing.T) {
	h := servidorRecovery(t, false)
	cookie := loginOK(t, h)
	rec := do2FAReq(t, h, cookie, "POST", "/api/me/2fa/recovery", `{}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("sin 2FA activo, POST /api/me/2fa/recovery devolvió HTTP %d, se esperaba 400 (%s)",
			rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "not_enabled") {
		t.Errorf("se esperaba not_enabled: %s", rec.Body.String())
	}
}
