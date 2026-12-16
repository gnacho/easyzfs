package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/apikeys"
	"easyzfs/internal/db"
)

func nuevoManager(t *testing.T) *Manager {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	_, _ = d.Exec(`INSERT OR IGNORE INTO users(user, role, pass_hash) VALUES ('admin','admin','x')`)
	_, _ = d.Exec(`INSERT OR IGNORE INTO users(user, role, pass_hash) VALUES ('user1','user','x')`)
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		t.Fatal(err)
	}
	return &Manager{db: d, secret: secret}
}

func parseCookieToken(v string) (token string) {
	token, _, _ = strings.Cut(v, "|")
	return token
}

func TestCreateAndValidateSession(t *testing.T) {
	m := nuevoManager(t)
	cookie, err := m.CreateSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !cookie.HttpOnly {
		t.Error("cookie debería ser HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite esperado Lax (%d), got %d", http.SameSiteLaxMode, cookie.SameSite)
	}

	user, role, ok := m.Validate(context.Background(), cookie.Value)
	if !ok {
		t.Fatal("sesión válida rechazada")
	}
	if user != "admin" || role != "admin" {
		t.Fatalf("esperado admin/admin, got %s/%s", user, role)
	}

	// El viewer también recupera su rol
	c2, _ := m.CreateSession(context.Background(), "user1")
	_, role2, ok2 := m.Validate(context.Background(), c2.Value)
	if !ok2 || role2 != "user" {
		t.Fatalf("esperado user, got %s ok=%v", role2, ok2)
	}
}

func TestValidateRejectsTamperedSignature(t *testing.T) {
	m := nuevoManager(t)
	cookie, _ := m.CreateSession(context.Background(), "admin")
	tampered := cookie.Value[:len(cookie.Value)-4] + "xxxx"
	_, _, ok := m.Validate(context.Background(), tampered)
	if ok {
		t.Error("firma alterada debería rechazarse")
	}
}

func TestValidateRejectsExpiredSession(t *testing.T) {
	m := nuevoManager(t)
	cookie, err := m.CreateSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	token := parseCookieToken(cookie.Value)
	_, _ = m.db.Exec("UPDATE sessions SET expires_at=? WHERE token=?",
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), token)
	_, _, ok := m.Validate(context.Background(), cookie.Value)
	if ok {
		t.Error("sesión expirada debería rechazarse")
	}
}

func TestValidateRejectsBogusCookie(t *testing.T) {
	m := nuevoManager(t)
	for _, v := range []string{"", "sinpipe", "|", "token|mal"} {
		_, _, ok := m.Validate(context.Background(), v)
		if ok {
			t.Errorf("cookie %q debería rechazarse", v)
		}
	}
}

func TestRoleFromContext(t *testing.T) {
	if RoleFromContext(context.Background()) != "" {
		t.Error("contexto vacío debería devolver ''")
	}
	ctx := context.WithValue(context.Background(), ctxRole, "admin")
	if RoleFromContext(ctx) != "admin" {
		t.Error("context con role debería devolver 'admin'")
	}
}

func TestDestroySession(t *testing.T) {
	m := nuevoManager(t)
	cookie, _ := m.CreateSession(context.Background(), "admin")
	m.DestroySession(context.Background(), cookie.Value)
	_, _, ok := m.Validate(context.Background(), cookie.Value)
	if ok {
		t.Error("sesión destruida debería rechazarse")
	}
}

func TestDestroyUserSessions(t *testing.T) {
	m := nuevoManager(t)
	c1, _ := m.CreateSession(context.Background(), "admin")
	c2, _ := m.CreateSession(context.Background(), "admin")
	t2 := parseCookieToken(c2.Value)

	if err := m.DestroyUserSessions(context.Background(), "admin", t2); err != nil {
		t.Fatal(err)
	}
	_, _, ok := m.Validate(context.Background(), c1.Value)
	if ok {
		t.Error("c1 debería estar destruida")
	}
	_, _, ok = m.Validate(context.Background(), c2.Value)
	if !ok {
		t.Error("c2 debería seguir viva")
	}
}

func TestExpiredCookie(t *testing.T) {
	m := nuevoManager(t)
	c := m.ExpiredCookie()
	if c.MaxAge != -1 {
		t.Errorf("ExpiredCookie MaxAge esperado -1, got %d", c.MaxAge)
	}
}

func TestPurgeExpired(t *testing.T) {
	m := nuevoManager(t)
	c1, _ := m.CreateSession(context.Background(), "admin")
	token := parseCookieToken(c1.Value)
	_, _ = m.db.Exec("UPDATE sessions SET expires_at=? WHERE token=?",
		time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), token)
	if err := m.PurgeExpired(context.Background()); err != nil {
		t.Fatal(err)
	}
	_, _, ok := m.Validate(context.Background(), c1.Value)
	if ok {
		t.Error("sesión expirada debería haberse purgado")
	}
}

func TestSignDeterministic(t *testing.T) {
	m := nuevoManager(t)
	s1 := m.sign("abc")
	s2 := m.sign("abc")
	if s1 != s2 {
		t.Error("sign debería ser determinista")
	}
	if s1 == m.sign("abcd") {
		t.Error("tokens distintos deberían tener firmas distintas")
	}
	if len(s1) != 64 {
		t.Errorf("firma esperada 64 hex chars, got %d", len(s1))
	}
	if _, err := hex.DecodeString(s1); err != nil {
		t.Errorf("firma no es hex válido: %v", err)
	}
}

func TestTokenRandomness(t *testing.T) {
	m := nuevoManager(t)
	c1, _ := m.CreateSession(context.Background(), "admin")
	c2, _ := m.CreateSession(context.Background(), "user1")
	t1 := parseCookieToken(c1.Value)
	t2 := parseCookieToken(c2.Value)
	if t1 == t2 {
		t.Error("tokens deberían ser únicos")
	}
	if len(t1) != 64 {
		t.Errorf("token esperado 64 hex chars, got %d", len(t1))
	}
}

func TestSignPendingRoundTrip(t *testing.T) {
	m := nuevoManager(t)
	pending, err := m.SignPending("admin")
	if err != nil {
		t.Fatal(err)
	}
	user, ok := m.VerifyPending(pending)
	if !ok || user != "admin" {
		t.Fatalf("pending válido rechazado: user=%q ok=%v", user, ok)
	}
}

func TestVerifyPendingRejectsTampered(t *testing.T) {
	m := nuevoManager(t)
	pending, err := m.SignPending("admin")
	if err != nil {
		t.Fatal(err)
	}
	// Cambia un carácter del payload: la firma no cuadra.
	bad := "usuario" + pending[len("admin"):]
	if _, ok := m.VerifyPending(bad); ok {
		t.Error("pending manipulado aceptado")
	}
}

func TestVerifyPendingRejectsExpired(t *testing.T) {
	m := nuevoManager(t)
	pending, err := m.SignPending("admin")
	if err != nil {
		t.Fatal(err)
	}
	// Verificar con el tiempo congelado tras la expiración: recomponer el
	// token con una expiración pasada usando la misma firma.
	_, rest, _ := strings.Cut(pending, "|")
	_, sig, _ := strings.Cut(rest, "|")
	expired := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	bad := "admin|" + expired + "|" + sig
	if _, ok := m.VerifyPending(bad); ok {
		t.Error("pending caducado aceptado")
	}
}

func TestVerifyPendingRejectsBogus(t *testing.T) {
	m := nuevoManager(t)
	if _, ok := m.VerifyPending(""); ok {
		t.Error("pending vacío aceptado")
	}
	if _, ok := m.VerifyPending("solo-un-campo"); ok {
		t.Error("pending malformado aceptado")
	}
}

// --- API keys de solo lectura (#87) ---

// Con una API key válida: GET pasa con rol user; POST/PUT dan 403.
func TestMiddlewareAPIKeyReadOnly(t *testing.T) {
	m := nuevoManager(t)
	ks := apikeys.NewStore(m.db)
	key, err := ks.Create(context.Background(), "monitoring")
	if err != nil {
		t.Fatal(err)
	}
	m.SetAPIKeys(ks)

	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, role := UserFromContext(r.Context()), RoleFromContext(r.Context())
		w.Header().Set("X-User", user)
		w.Header().Set("X-Role", role)
		w.WriteHeader(http.StatusOK)
	})
	h := m.Middleware(inner)

	// GET con Bearer → 200, user apikey:monitoring, role user.
	req := httptest.NewRequest(http.MethodGet, "/api/pools", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET con key: %d, esperado 200", rec.Code)
	}
	if rec.Header().Get("X-User") != "apikey:monitoring" || rec.Header().Get("X-Role") != "user" {
		t.Fatalf("ctx inyectado: user=%q role=%q", rec.Header().Get("X-User"), rec.Header().Get("X-Role"))
	}

	// POST con Bearer → 403 (solo lectura).
	req = httptest.NewRequest(http.MethodPost, "/api/pools", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+key)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Fatalf("POST con key: %d, esperado 403", rec.Code)
	}

	// Sin credenciales → 401.
	req = httptest.NewRequest(http.MethodGet, "/api/pools", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("sin credenciales: %d, esperado 401", rec.Code)
	}
}

// proxmenuxSig firma "user\nrole\ntimestamp" con la clave HMAC del contrato.
func proxmenuxSig(secret []byte, user, role, stamp string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(user + "\n" + role + "\n" + stamp))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestVerifyProxMenux(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	stamp := strconv.FormatInt(now.Unix(), 10)

	req := func(user, role, stamp, sig string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/api/pools", nil)
		r.Header.Set("X-ProxMenux-User", user)
		r.Header.Set("X-ProxMenux-Role", role)
		r.Header.Set("X-ProxMenux-Timestamp", stamp)
		r.Header.Set("X-ProxMenux-Signature", sig)
		return r
	}

	t.Run("firma valida admin", func(t *testing.T) {
		sig := proxmenuxSig(secret, "alice", "admin", stamp)
		got, role, ok := VerifyProxMenux(req("alice", "admin", stamp, sig), secret, now)
		if !ok || got != "alice" || role != "admin" {
			t.Fatalf("got=%q role=%q ok=%v", got, role, ok)
		}
	})

	t.Run("usuario percent-encoded se des-encode", func(t *testing.T) {
		enc := "nacho%20garc%C3%ADa"
		sig := proxmenuxSig(secret, enc, "user", stamp)
		got, role, ok := VerifyProxMenux(req(enc, "user", stamp, sig), secret, now)
		if !ok || got != "nacho garcía" || role != "user" {
			t.Fatalf("got=%q role=%q ok=%v", got, role, ok)
		}
	})

	t.Run("rol viewer", func(t *testing.T) {
		sig := proxmenuxSig(secret, "bob", "viewer", stamp)
		_, role, ok := VerifyProxMenux(req("bob", "viewer", stamp, sig), secret, now)
		if !ok || role != "viewer" {
			t.Fatalf("role=%q ok=%v", role, ok)
		}
	})

	t.Run("timestamp fuera de ventana", func(t *testing.T) {
		old := strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10)
		sig := proxmenuxSig(secret, "alice", "admin", old)
		if _, _, ok := VerifyProxMenux(req("alice", "admin", old, sig), secret, now); ok {
			t.Fatal("aceptó timestamp caducado")
		}
	})

	t.Run("firma incorrecta", func(t *testing.T) {
		sig := proxmenuxSig(secret, "alice", "admin", stamp)
		// Cambia el primer carácter por otro distinto: con "0" fijo, una
		// firma que ya empezaba por "0" seguía siendo válida.
		first := "0"
		if sig[0] == '0' {
			first = "1"
		}
		sig = first + sig[1:]
		if _, _, ok := VerifyProxMenux(req("alice", "admin", stamp, sig), secret, now); ok {
			t.Fatal("aceptó firma incorrecta")
		}
	})

	t.Run("rol desconocido", func(t *testing.T) {
		sig := proxmenuxSig(secret, "alice", "owner", stamp)
		if _, _, ok := VerifyProxMenux(req("alice", "owner", stamp, sig), secret, now); ok {
			t.Fatal("aceptó rol desconocido")
		}
	})

	t.Run("sin secret no valida", func(t *testing.T) {
		if _, _, ok := VerifyProxMenux(req("alice", "admin", stamp, ""), nil, now); ok {
			t.Fatal("validó sin secret")
		}
	})
}

func TestMiddlewareProxMenux(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	stamp := strconv.FormatInt(time.Now().Unix(), 10)
	m := nuevoManager(t)
	m.SetProxMenux(secret)

	var gotUser, gotRole string
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser = UserFromContext(r.Context())
		gotRole = RoleFromContext(r.Context())
		w.WriteHeader(200)
	}))

	t.Run("firma valida inyecta rol", func(t *testing.T) {
		gotUser, gotRole = "", ""
		r := httptest.NewRequest(http.MethodGet, "/api/pools", nil)
		r.Header.Set("X-ProxMenux-User", "alice")
		r.Header.Set("X-ProxMenux-Role", "admin")
		r.Header.Set("X-ProxMenux-Timestamp", stamp)
		r.Header.Set("X-ProxMenux-Signature", proxmenuxSig(secret, "alice", "admin", stamp))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != 200 || gotUser != "alice" || gotRole != "admin" {
			t.Fatalf("code=%d user=%q role=%q", rec.Code, gotUser, gotRole)
		}
	})

	t.Run("sin headers → 401 (no cookie ni api key)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/pools", nil))
		if rec.Code != 401 {
			t.Fatalf("code=%d, esperado 401", rec.Code)
		}
	})
}
