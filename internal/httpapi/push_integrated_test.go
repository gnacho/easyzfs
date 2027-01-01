// push_integrated_test.go — en modo integrado no se ofrece push de navegador
// (#562). La identidad la firma el Monitor y no hay fila en users, que es a
// quien referencia push_subscriptions, así que suscribirse moría con un 500 y
// "FOREIGN KEY constraint failed" debajo.
package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/push"
	"easyzfs/internal/users"
)

const secretoIntegrado = "secreto-integrado-de-prueba-xxxx"

// servidorIntegrado — el mismo servidor de serverPushPrueba con las claves
// VAPID puestas, pero en modo integrado: lo que se mide es el modo, no la falta
// de configuración.
func servidorIntegrado(t *testing.T) http.Handler {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	us := users.NewStore(d)
	if err := us.Bootstrap(context.Background(), "adminpass-largo"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		t.Fatalf("vapid: %v", err)
	}
	cfg := &config.Config{
		VAPIDPublicKey:  pub,
		VAPIDPrivateKey: priv,
		VAPIDSubject:    "mailto:easyzfs@localhost",
	}
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	am.SetProxMenux([]byte(secretoIntegrado))
	return NewServer(Deps{
		Cfg: cfg, DB: d, Auth: am, Users: us, Push: push.New(cfg, d, nil),
	}).Handler()
}

// peticionFirmada — petición con la firma del Monitor, que es como entra un
// usuario en modo integrado (no hay cookie ni fila en users).
func peticionFirmada(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secretoIntegrado))
	mac.Write([]byte("proxmenux\nadmin\n" + stamp))
	r.Header.Set("X-ProxMenux-User", "proxmenux")
	r.Header.Set("X-ProxMenux-Role", "admin")
	r.Header.Set("X-ProxMenux-Timestamp", stamp)
	r.Header.Set("X-ProxMenux-Signature", hex.EncodeToString(mac.Sum(nil)))
	return r
}

func codigoDeError(t *testing.T, cuerpo string) string {
	t.Helper()
	// writeErr escribe {"error": <código>, "message": …}; el frontend lo lee en
	// ApiError.code.
	var e struct {
		Code string `json:"error"`
	}
	if err := json.Unmarshal([]byte(cuerpo), &e); err != nil {
		t.Fatalf("respuesta no es JSON de error: %v (%s)", err, cuerpo)
	}
	return e.Code
}

func TestEnModoIntegradoNoSeOfrecePush(t *testing.T) {
	h := servidorIntegrado(t)

	casos := []struct {
		nombre string
		method string
		path   string
		body   string
	}{
		{"clave vapid", "GET", "/api/push/vapid-public-key", ""},
		{"suscribirse", "POST", "/api/push/subscribe", `{"endpoint":"https://example.test/x",` +
			`"keys":{"p256dh":"` + strings.Repeat("A", 87) + `","auth":"` + strings.Repeat("A", 22) + `"}}`},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, peticionFirmada(t, c.method, c.path, c.body))
			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("HTTP %d, se esperaba 503 (cuerpo: %s)", w.Code, w.Body.String())
			}
			if got := codigoDeError(t, w.Body.String()); got != "push_integrated_mode" {
				t.Errorf("code = %q, se esperaba push_integrated_mode", got)
			}
			// El 500 de la FK era el síntoma original: que no vuelva disfrazado.
			if strings.Contains(w.Body.String(), "FOREIGN KEY") {
				t.Error("la respuesta sigue llevando el error de clave ajena de SQLite")
			}
		})
	}
}

// Sin modo integrado el push sigue ofreciéndose: si no, el test de arriba
// pasaría igual con push roto del todo.
func TestSinModoIntegradoElPushSigueDisponible(t *testing.T) {
	h, cookie, _ := serverPushPrueba(t)
	w := doReq(t, h, cookie, "GET", "/api/push/vapid-public-key", "")
	if w.Code != http.StatusOK {
		t.Fatalf("HTTP %d, se esperaba 200 (cuerpo: %s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "publicKey") {
		t.Errorf("la respuesta no trae la clave pública: %s", w.Body.String())
	}
}
