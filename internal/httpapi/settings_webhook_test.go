// settings_webhook_test.go — la URL del webhook de notificaciones no sale por
// GET /api/settings, y ese endpoint exige admin (#341).
//
// Lo que no puede volver a pasar, MEDIDO sobre el código anterior:
//
//	GET /api/settings como admin    (rol admin ) -> HTTP 200; webhook completo: true
//	GET /api/settings como user1    (rol user  ) -> HTTP 200; webhook completo: true
//	GET /api/settings con API key de SOLO LECTURA -> HTTP 200; webhook completo: true
//	GET /api/settings como viewer integrado       -> HTTP 200; webhook completo: true
//
// Una URL de webhook es una credencial de portador: quien la tiene publica en
// ese canal desde donde quiera. El proyecto ya lo trataba así en
// GET /api/channels, que es admin y devuelve `token_set: bool` en vez del token.
package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/apikeys"
	"easyzfs/internal/auth"
	"easyzfs/internal/channels"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/settings"
	"easyzfs/internal/users"
)

// El valor guardado lleva un trozo reconocible: los tests comprueban que ese
// trozo no aparece, no que no aparezca el host (que sí puede salir por canales).
const webhookDePrueba = "https://hooks.slack.com/services/T00000000/B00000000/XXXXsecretoXXXX"

type arnesWebhook struct {
	h            http.Handler
	am           *auth.Manager
	st           *settings.Store
	us           *users.Store
	d            *sql.DB
	claveLectura string
}

func servidorWebhook(t *testing.T) *arnesWebhook {
	t.Helper()
	ctx := context.Background()
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	us := users.NewStore(d)
	if err := us.Bootstrap(ctx, "adminpass-largo"); err != nil {
		t.Fatal(err)
	}
	if err := us.Create(ctx, "pepe", "password-larga-123", "user"); err != nil {
		t.Fatal(err)
	}
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	ks := apikeys.NewStore(d)
	clave, err := ks.Create(ctx, "monitorizacion")
	if err != nil {
		t.Fatal(err)
	}
	am.SetAPIKeys(ks)
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := st.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cur.Webhook = webhookDePrueba
	if err := st.Save(ctx, cur); err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Deps{
		Cfg: &config.Config{}, DB: d, Auth: am, Users: us,
		Channels: channels.New(channels.Config{}), ChannelStore: channels.NewStore(d),
		Settings: st, Actions: actions.NewService(d),
	})
	return &arnesWebhook{h: srv.Handler(), am: am, st: st, us: us, d: d, claveLectura: clave}
}

func (a *arnesWebhook) comoUsuario(t *testing.T, quien string) *httptest.ResponseRecorder {
	t.Helper()
	ck, err := a.am.CreateSession(context.Background(), quien)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/settings", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	return rec
}

// Quien no es admin no lee los ajustes, y desde luego no el webhook.
func TestGetSettingsExigeAdmin(t *testing.T) {
	a := servidorWebhook(t)

	rec := a.comoUsuario(t, "pepe")
	if rec.Code != http.StatusForbidden {
		t.Errorf("un usuario con rol 'user' recibió HTTP %d en GET /api/settings, se esperaba 403", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "XXXXsecretoXXXX") {
		t.Error("la respuesta a un no-admin trae la URL del webhook entera: es una credencial " +
			"de portador y se puede reutilizar fuera de EasyZFS")
	}

	if rec := a.comoUsuario(t, "admin"); rec.Code != http.StatusOK {
		t.Fatalf("el admin recibió HTTP %d, se esperaba 200", rec.Code)
	}
}

// La API key de solo lectura se reparte a scripts y a monitorización de
// terceros: es el peor sitio donde filtrar la credencial de otro servicio.
func TestLaAPIKeyDeSoloLecturaNoLeeLosAjustes(t *testing.T) {
	a := servidorWebhook(t)

	req := httptest.NewRequest("GET", "/api/settings", nil)
	req.Header.Set("Authorization", "Bearer "+a.claveLectura)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("la API key de solo lectura recibió HTTP %d, se esperaba 403", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "XXXXsecretoXXXX") {
		t.Error("la API key de solo lectura se lleva la URL del webhook: se entrega a terceros " +
			"con la promesa de que solo lee, y lo que lee es una credencial")
	}
}

// El rol viewer del modo integrado (#188) lo firma OTRO producto: tampoco.
func TestElViewerIntegradoNoLeeLosAjustes(t *testing.T) {
	a := servidorWebhook(t)

	am2 := auth.NewManager(a.d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	am2.SetProxMenux([]byte("secreto-integrado-de-prueba-xxxx"))
	h2 := NewServer(Deps{
		Cfg: &config.Config{}, DB: a.d, Auth: am2, Users: a.us,
		Channels: channels.New(channels.Config{}), ChannelStore: channels.NewStore(a.d),
		Settings: a.st, Actions: actions.NewService(a.d),
	}).Handler()

	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte("secreto-integrado-de-prueba-xxxx"))
	mac.Write([]byte("proxmenux\nviewer\n" + stamp))
	req := httptest.NewRequest("GET", "/api/settings", nil)
	req.Header.Set("X-ProxMenux-User", "proxmenux")
	req.Header.Set("X-ProxMenux-Role", "viewer")
	req.Header.Set("X-ProxMenux-Timestamp", stamp)
	req.Header.Set("X-ProxMenux-Signature", hex.EncodeToString(mac.Sum(nil)))
	rec := httptest.NewRecorder()
	h2.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Errorf("el viewer integrado recibió HTTP %d, se esperaba 403", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "XXXXsecretoXXXX") {
		t.Error("EasyZFS entrega la URL del webhook a una identidad firmada por otro producto")
	}
}

// Ni siquiera al admin: la URL acaba en el navegador, en los HAR y en los
// informes de fallo. Lo que sale es si hay uno configurado.
func TestNiAlAdminSeLeSirveLaURLDelWebhook(t *testing.T) {
	a := servidorWebhook(t)
	rec := a.comoUsuario(t, "admin")
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d", rec.Code)
	}
	cuerpo := rec.Body.String()
	if strings.Contains(cuerpo, "XXXXsecretoXXXX") {
		t.Error("GET /api/settings sigue sirviendo la URL del webhook entera")
	}

	var m map[string]any
	if err := json.Unmarshal([]byte(cuerpo), &m); err != nil {
		t.Fatal(err)
	}
	if v, ok := m["webhook"]; ok && v != "" {
		t.Errorf(`el campo "webhook" trae %q y tiene que salir vacío`, v)
	}
	set, ok := m["webhook_set"].(bool)
	if !ok {
		t.Fatal(`falta "webhook_set": sin él la UI no puede distinguir "no hay webhook" de "hay uno y no te lo digo"`)
	}
	if !set {
		t.Error(`"webhook_set" es false con un webhook guardado`)
	}
}

// El riesgo que introduce ocultar el campo: la vista de Ajustes devuelve en el
// PUT el mismo objeto que recibió en el GET, así que si el GET ya no trae la
// URL y el PUT la copia del cuerpo, guardar un umbral BORRA el webhook.
func TestGuardarLosUmbralesNoBorraElWebhook(t *testing.T) {
	a := servidorWebhook(t)
	ctx := context.Background()

	ck, err := a.am.CreateSession(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	// Lo que haría el frontend: leer, cambiar un umbral y devolverlo entero.
	rec := a.comoUsuario(t, "admin")
	var cuerpo map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &cuerpo); err != nil {
		t.Fatal(err)
	}
	cuerpo["cap_warn_pct"] = 70
	body, _ := json.Marshal(cuerpo)

	req := httptest.NewRequest("PUT", "/api/settings", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(ck)
	rec2 := httptest.NewRecorder()
	a.h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusNoContent {
		t.Fatalf("PUT /api/settings → HTTP %d: %s", rec2.Code, rec2.Body.String())
	}

	st, err := a.st.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Webhook != webhookDePrueba {
		t.Errorf("tras guardar un umbral el webhook almacenado es %q: cambiar el aviso de "+
			"capacidad ha desconfigurado las notificaciones en silencio", st.Webhook)
	}
	if st.CapWarnPct != 70 {
		t.Errorf("el umbral no se guardó: cap_warn_pct = %d", st.CapWarnPct)
	}
}

// Y el dato sigue en la base de datos: el struct de ajustes es a la vez
// contrato de API y formato de persistencia (json.Marshal sobre la columna
// `json`), así que esconder el webhook con una etiqueta `json:"-"` lo habría
// borrado del disco en el siguiente guardado.
func TestElWebhookSobreviveALaPersistencia(t *testing.T) {
	a := servidorWebhook(t)
	ctx := context.Background()

	cur, err := a.st.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cur.CapWarnPct = 61
	if err := a.st.Save(ctx, cur); err != nil {
		t.Fatal(err)
	}

	// Store nuevo sobre la misma BD: lee de verdad lo que hay escrito.
	otro, err := settings.NewStore(a.d)
	if err != nil {
		t.Fatal(err)
	}
	st, err := otro.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.Webhook != webhookDePrueba {
		t.Errorf("el webhook guardado en la BD es %q: ocultarlo de la respuesta no puede "+
			"borrarlo del disco", st.Webhook)
	}
}

// Quien sí tiene que poder consultarlo y cambiarlo es el admin, por el endpoint
// de canales, que es donde vive esa gestión.
func TestElAdminSigueGestionandoElWebhookPorCanales(t *testing.T) {
	a := servidorWebhook(t)
	ctx := context.Background()
	ck, err := a.am.CreateSession(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/channels", nil)
	req.AddCookie(ck)
	rec := httptest.NewRecorder()
	a.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/channels → HTTP %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "XXXXsecretoXXXX") {
		t.Error("GET /api/channels ya no devuelve la URL del webhook: si se cierra también " +
			"esta puerta, el admin no tiene dónde ver ni editar lo que configuró")
	}
}
