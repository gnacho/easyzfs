package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	eztotp "easyzfs/internal/totp"
	"easyzfs/internal/users"
)

// setupReplayServer monta un servidor con 2FA ya activo (secreto puesto
// directamente en BD, sin pasar por /api/me/2fa/confirm) para que
// totp_last_step quede en 0 y la primera prueba de login sea limpia.
func setupReplayServer(t *testing.T) (http.Handler, string) {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	us := users.NewStore(d)
	if err := us.Create(context.Background(), "admin", "password123", "admin"); err != nil {
		t.Fatalf("create: %v", err)
	}
	secret, err := eztotp.Secret()
	if err != nil {
		t.Fatal(err)
	}
	if err := us.SetTOTPSecret(context.Background(), "admin", secret); err != nil {
		t.Fatal(err)
	}
	if err := us.TOTPActivate(context.Background(), "admin"); err != nil {
		t.Fatal(err)
	}
	secretKey := make([]byte, 32)
	am := auth.NewManager(d, secretKey, false)
	srv := NewServer(Deps{
		Cfg:   &config.Config{Mock: true},
		DB:    d,
		Auth:  am,
		Users: us,
	})
	return srv.Handler(), secret
}

// TestLogin2FACodeReplayRechazado — regresión del replay de código TOTP
// (CWE-294): el mismo pending + el mismo código válido NO debe poder crear
// dos sesiones. Antes del fix, el segundo intento devolvía 200 y una segunda
// cookie de sesión independiente.
func TestLogin2FACodeReplayRechazado(t *testing.T) {
	h, secret := setupReplayServer(t)

	rec, _ := loginReal(t, h, `{"user":"admin","password":"password123"}`)
	if rec.Code != 200 {
		t.Fatalf("login paso 1: status %d (%s)", rec.Code, rec.Body.String())
	}
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	pending, _ := m["pending"].(string)
	if pending == "" {
		t.Fatal("falta el token pending")
	}

	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Primer uso: debe funcionar (código y pending válidos).
	rec1 := do2FAReq(t, h, nil, "POST", "/api/login/2fa", `{"pending":"`+pending+`","code":"`+code+`"}`)
	if rec1.Code != 200 {
		t.Fatalf("primer uso: status %d, want 200 (%s)", rec1.Code, rec1.Body.String())
	}
	if len(rec1.Result().Cookies()) == 0 {
		t.Fatal("primer uso no fijó cookie de sesión")
	}

	// Replay: mismo pending + mismo código TOTP. Debe rechazarse.
	rec2 := do2FAReq(t, h, nil, "POST", "/api/login/2fa", `{"pending":"`+pending+`","code":"`+code+`"}`)
	if rec2.Code == 200 {
		t.Fatalf("replay aceptado: status %d, cookies=%v (el código ya se había usado)",
			rec2.Code, rec2.Result().Cookies())
	}
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("replay: status %d, want 401 (%s)", rec2.Code, rec2.Body.String())
	}
}
