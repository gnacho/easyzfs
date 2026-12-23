package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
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

	"github.com/pquerna/otp/totp"
)

func servidorAuditoria(t *testing.T) (http.Handler, *http.Cookie, *sql.DB) {
	t.Helper()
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
	us := users.NewStore(d)
	if err := us.Bootstrap(context.Background(), "adminpass-largo"); err != nil {
		t.Fatal(err)
	}
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Deps{
		Cfg: &config.Config{}, DB: d, Auth: am, Users: us, Settings: st,
		Actions: actions.NewService(d), APIKeys: apikeys.NewStore(d),
		Channels: channels.New(channels.Config{}), ChannelStore: channels.NewStore(d),
	})
	cookie, err := am.CreateSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	return srv.Handler(), cookie, d
}

// entradas — filas de audit_log como "accion target actor".
func entradas(t *testing.T, d *sql.DB) []string {
	t.Helper()
	rows, err := d.Query(`SELECT action, target, actor FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a, tg, ac string
		if err := rows.Scan(&a, &tg, &ac); err != nil {
			t.Fatal(err)
		}
		out = append(out, a+" "+tg+" "+ac)
	}
	return out
}

// #369: estas acciones de admin no dejaban rastro en Actividad. Cada una
// tiene que dejar su fila con el actor y el sujeto, y ninguna puede llevar un
// secreto (la clave de la API, el token o la URL del canal).
func TestLasAccionesSensiblesQuedanEnLaActividad(t *testing.T) {
	h, cookie, d := servidorAuditoria(t)

	w := doReq(t, h, cookie, "POST", "/api/keys", `{"name":"grafana"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/keys %d: %s", w.Code, w.Body.String())
	}
	var creada struct{ Key string }
	_ = json.Unmarshal(w.Body.Bytes(), &creada)
	var id int64
	if err := d.QueryRow(`SELECT id FROM api_keys WHERE name='grafana'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if w := doReq(t, h, cookie, "DELETE", fmt.Sprintf("/api/keys/%d", id), ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE key %d: %s", w.Code, w.Body.String())
	}
	if w := doReq(t, h, cookie, "PUT", "/api/channels/ntfy",
		`{"url":"https://ntfy.example/topic-secreto","token":"tok-123"}`); w.Code != http.StatusOK {
		t.Fatalf("PUT ntfy %d: %s", w.Code, w.Body.String())
	}
	if w := doReq(t, h, cookie, "DELETE", "/api/channels/ntfy", ""); w.Code != http.StatusOK {
		t.Fatalf("DELETE ntfy %d: %s", w.Code, w.Body.String())
	}
	if w := doReq(t, h, cookie, "DELETE", "/api/users/admin/2fa", ""); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE 2fa %d: %s", w.Code, w.Body.String())
	}

	got := entradas(t, d)
	want := []string{
		"apikey.create grafana admin",
		fmt.Sprintf("apikey.delete %d admin", id),
		"channel.update ntfy admin",
		"channel.delete ntfy admin",
		"user.2fa_disable admin admin",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit_log:\n%s\n\nesperaba:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	var todo string
	_ = d.QueryRow(`SELECT group_concat(action||target||actor||coalesce(detail,''), '|') FROM audit_log`).Scan(&todo)
	for _, secreto := range []string{creada.Key, "tok-123", "topic-secreto"} {
		if secreto != "" && strings.Contains(todo, secreto) {
			t.Errorf("audit_log contiene un secreto: %q", secreto)
		}
	}
}

// Lo que falla no se registra: Actividad dice lo que pasó, no lo que se intentó.
func TestUnaAccionRechazadaNoQuedaEnLaActividad(t *testing.T) {
	h, cookie, d := servidorAuditoria(t)
	for _, c := range []struct{ m, p string }{
		{"DELETE", "/api/keys/999"},
		{"DELETE", "/api/channels/inexistente"},
		{"PUT", "/api/channels/ntfy"},
		{"DELETE", "/api/users/nadie/2fa"},
	} {
		body := ""
		if c.m == "PUT" {
			body = `{"url":"no es una url"}`
		}
		if w := doReq(t, h, cookie, c.m, c.p, body); w.Code < 400 {
			t.Fatalf("%s %s: %d, esperaba un error", c.m, c.p, w.Code)
		}
	}
	if got := entradas(t, d); len(got) != 0 {
		t.Errorf("acciones rechazadas en audit_log: %v", got)
	}
}

// Activar y desactivar el 2FA propio también queda en Actividad.
func TestActivarYDesactivarEl2FAQuedaEnLaActividad(t *testing.T) {
	h, cookie, d := servidorAuditoria(t)
	secret := enable2FA(t, h, cookie)
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if w := doReq(t, h, cookie, "POST", "/api/me/2fa/disable", `{"code":"`+code+`"}`); w.Code != http.StatusNoContent {
		t.Fatalf("disable %d: %s", w.Code, w.Body.String())
	}
	got := strings.Join(entradas(t, d), "\n")
	if want := "user.2fa_enable admin admin\nuser.2fa_disable admin admin"; got != want {
		t.Errorf("audit_log:\n%s\n\nesperaba:\n%s", got, want)
	}
}
