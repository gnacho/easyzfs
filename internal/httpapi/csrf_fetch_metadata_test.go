package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/apikeys"
	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/settings"
	"easyzfs/internal/users"
)

// #388: SameSite=Lax deja pasar la cookie desde otro origen del mismo sitio
// (otro puerto del mismo host, otro subdominio). Un POST text/plain no lleva
// preflight, así que bastaba una página así para crear un admin.

func peticionDesde(t *testing.T, h http.Handler, cookie *http.Cookie, metodo, ruta, body, sitio string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(metodo, "http://192.168.1.100:8080"+ruta, strings.NewReader(body))
	r.Host = "192.168.1.100:8080"
	r.RemoteAddr = "192.168.1.50:5555"
	r.Header.Set("Content-Type", "text/plain;charset=UTF-8")
	if sitio != "" {
		r.Header.Set("Sec-Fetch-Site", sitio)
		r.Header.Set("Origin", "http://192.168.1.100:8006")
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const altaIntruso = `{"user":"intruso","password":"clave-del-atacante-123","role":"admin"}`

func existeUsuario(t *testing.T, h http.Handler, cookie *http.Cookie, nombre string) bool {
	t.Helper()
	w := peticionDesde(t, h, cookie, "GET", "/api/users", "", "")
	return strings.Contains(w.Body.String(), `"`+nombre+`"`)
}

func TestMutacionDesdeOtroOrigenDelMismoSitioSeRechaza(t *testing.T) {
	for _, csrf := range []string{"", "1"} {
		for _, sitio := range []string{"same-site", "cross-site"} {
			t.Run(sitio+"/CSRF_CHECK="+csrf, func(t *testing.T) {
				t.Setenv("CSRF_CHECK", csrf)
				h, cookie, _ := servidorAuditoria(t)
				w := peticionDesde(t, h, cookie, "POST", "/api/users", altaIntruso, sitio)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"csrf"`) {
					t.Fatalf("%d %s, esperaba 403 csrf", w.Code, w.Body.String())
				}
				if existeUsuario(t, h, cookie, "intruso") {
					t.Fatal("se creó el usuario igualmente")
				}
			})
		}
	}
}

// La UI (same-origin), los scripts y curl (sin la cabecera) siguen igual, y
// las lecturas no se tocan aunque vengan de otro origen.
func TestLaPropiaUIYLosScriptsNoSeVenAfectados(t *testing.T) {
	for i, sitio := range []string{"same-origin", "none", ""} {
		h, cookie, _ := servidorAuditoria(t)
		nombre := "legitimo" + strconv.Itoa(i)
		body := `{"user":"` + nombre + `","password":"una-clave-bastante-larga-1","role":"user"}`
		if w := peticionDesde(t, h, cookie, "POST", "/api/users", body, sitio); w.Code != http.StatusCreated {
			t.Errorf("Sec-Fetch-Site=%q: %d %s, esperaba 201", sitio, w.Code, w.Body.String())
		}
	}
	h, cookie, _ := servidorAuditoria(t)
	if w := peticionDesde(t, h, cookie, "GET", "/api/users", "", "cross-site"); w.Code != http.StatusOK {
		t.Errorf("GET desde otro sitio: %d, las lecturas no deben cambiar", w.Code)
	}
}

// En modo integrado la identidad es una firma del Monitor, no una cookie que
// el navegador adjunte solo: no hay CSRF y la comprobación no se aplica.
func TestEnModoIntegradoNoSeAplica(t *testing.T) {
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	secreto := []byte("secreto-integrado-de-prueba-xxxx")
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	am.SetProxMenux(secreto)
	h := NewServer(Deps{
		Cfg: &config.Config{BasePath: "/plugins/easyzfs", PluginSecret: secreto},
		DB:  d, Auth: am, Users: users.NewStore(d), Settings: st,
		Actions: actions.NewService(d), APIKeys: apikeys.NewStore(d),
	}).Handler()

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, secreto)
	mac.Write([]byte("proxmenux\nadmin\n" + stamp))
	r := httptest.NewRequest("POST", "/api/keys", strings.NewReader(`{"name":"monitor"}`))
	r.Header.Set("Sec-Fetch-Site", "same-site")
	r.Header.Set("X-ProxMenux-User", "proxmenux")
	r.Header.Set("X-ProxMenux-Role", "admin")
	r.Header.Set("X-ProxMenux-Timestamp", stamp)
	r.Header.Set("X-ProxMenux-Signature", hex.EncodeToString(mac.Sum(nil)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("modo integrado: %d %s, esperaba 200", w.Code, w.Body.String())
	}
}
