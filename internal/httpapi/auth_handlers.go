// auth_handlers.go — login/logout/me/cambio de contraseña propio.
package httpapi

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"

	"easyzfs/internal/auth"
	"easyzfs/internal/totp"
	"easyzfs/internal/users"
)

// --- Rate limiting de /api/login ---
// Limiter en memoria por IP+usuario: máx. 5 intentos/min y bloqueo de 15 min
// tras 10 fallos consecutivos. Respuesta: 429 {"error":"rate_limited"}.
const (
	loginMaxPerMinute  = 5
	loginBlockAfter    = 10
	loginWindow        = time.Minute
	loginBlockDuration = 15 * time.Minute

	// loginMaxKeys — tope duro de claves vivas. Existe porque la clave
	// incluye el usuario y un solo cliente puede fabricar claves nuevas sin
	// límite con solo cambiar el nombre que envía.
	loginMaxKeys = 1024
)

// loginAttempt — estado del limiter para una clave IP+usuario.
type loginAttempt struct {
	mu        sync.Mutex
	window    []time.Time // timestamps de intentos en la ventana deslizante
	failures  int         // fallos consecutivos
	blockedTo time.Time   // bloqueado hasta

	// visto — último contacto con esta clave, pase lo que pase: alta, intento
	// concedido, intento denegado, fallo o acierto. Es lo único que la higiene
	// mira para decidir si una clave ya no hace falta. Antes se deducía de la
	// ventana y de blockedTo, y una entrada recién creada no tiene ni lo uno
	// ni lo otro: se la tomaba por abandonada desde hacía dos mil años y se
	// borraba a sí misma en el acto (#339).
	visto time.Time
}

// loginLimiter agrupa los intentos por clave "IP|usuario".
type loginLimiter struct {
	mu  sync.Mutex
	att map[string]*loginAttempt
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{att: map[string]*loginAttempt{}}
}

// allow registra un intento y dice si puede proceder (y cuándo reintentar).
//
// El intento se anota ANTES de pasar la higiene, y la higiene nunca toca la
// clave en curso. Al revés -que es como estaba- la entrada recién creada
// llegaba a la purga con la ventana vacía y sin fallos, o sea indistinguible de
// una abandonada, y se borraba a sí misma; a partir de ahí cada clave nueva era
// un objeto huérfano fuera del mapa, allow la veía siempre limpia y failure no
// la encontraba para anotar nada. Medido: con el mapa en su tope, 50 intentos
// contra un usuario, 0 rechazados (#339).
func (l *loginLimiter) allow(key string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	a, ok := l.att[key]
	if !ok {
		a = &loginAttempt{visto: now}
		l.att[key] = a
	}
	l.mu.Unlock()

	permitido, espera := a.registra(now)
	l.higiene(key, now)
	return permitido, espera
}

// registra decide y anota el intento sobre la entrada de una clave.
func (a *loginAttempt) registra(now time.Time) (bool, time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.visto = now
	if now.Before(a.blockedTo) {
		return false, time.Until(a.blockedTo)
	}
	// ventana deslizante de 1 minuto
	cut := now.Add(-loginWindow)
	kept := a.window[:0]
	for _, t := range a.window {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	a.window = kept
	if len(a.window) >= loginMaxPerMinute {
		return false, loginWindow - now.Sub(a.window[0])
	}
	a.window = append(a.window, now)
	return true, 0
}

// higiene acota la memoria del mapa. Dos reglas y un orden:
//
//  1. Se van las claves sin contacto en más de lo que dura un bloqueo entero,
//     que ya no pueden decidir nada. Ni la clave en curso ni ninguna bloqueada:
//     las bloqueadas son justo las que hay que conservar, porque borrarlas
//     levanta el bloqueo.
//
//  2. Si aun así se pasa del tope, se sacrifica por este orden, y es el orden
//     entero el que sostiene el peso (#343):
//
//     a) las que no recuerdan nada: ni fallos ni bloqueo. Más antigua primero.
//     b) las que llevan fallos acumulados pero todavía no bloquean. MENOS
//     fallos primero, y a igualdad la más antigua.
//     c) las bloqueadas NO SE DESALOJAN NUNCA, aunque haya que pasarse del
//     tope. Desalojar un bloqueo vigente es levantarlo.
//
// El tramo (b) ordenado por fallos es lo que impide resetear el contador a base
// de inundar: para desplazar una clave con nueve fallos hay que llenar el mapa
// de claves con nueve fallos propios, y el décimo arma un bloqueo, que ya no se
// toca. El ataque tiene que bloquearse a sí mismo para funcionar.
//
// MEDIDO sobre la versión que solo miraba 'visto', con la avalancha llegando un
// segundo después -el caso realista-: la clave bajo ataque se purgaba 200 de
// 200 veces, y solo 19 de 50 claves con cinco fallos sobrevivían. El contador
// volvía a cero y el bloqueo no armaba nunca.
//
// Que los bloqueos sean intocables parece abrir la puerta a reventar la memoria
// con bloqueos, y no la abre, por aritmética MEDIDA en este equipo:
//
//   - una clave bloqueada ocupa ~208 B (2,0 MiB las 10.000, 19,4 MiB las 100.000)
//   - cada bloqueo cuesta 10 contraseñas verificadas, y la verificación es
//     argon2id con m=64 MiB y t=3: 52 ms por intento, unos 19 por segundo y
//     core. El usuario inexistente paga el mismo hash falso, así que no hay
//     atajo por ahí.
//   - un bloqueo dura 15 minutos, así que ese es el plazo para acumularlos:
//     cuatro cores al 100% dan ~68.000 fallos, o sea ~6.800 claves bloqueadas,
//     1,4 MiB. Tres órdenes de magnitud por debajo del MemoryMax=256M.
//
// Y mucho antes de eso revienta otra cosa: argon2id reserva 64 MiB por hash en
// vuelo, así que cuatro verificaciones concurrentes ya son 256 MiB. El límite
// de memoria lo marca el hashing, no este mapa.
//
// La versión anterior sí sacrificaba bloqueos, y el test del caso extremo lo
// cazó: con el mapa lleno de bloqueos, reintentar levantaba el propio.
func (l *loginLimiter) higiene(actual string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.att) <= loginMaxKeys {
		return
	}
	type viva struct {
		key      string
		visto    time.Time
		failures int
	}
	vivas := make([]viva, 0, len(l.att))
	for k, v := range l.att {
		if k == actual {
			continue
		}
		v.mu.Lock()
		vi, bt, fa := v.visto, v.blockedTo, v.failures
		v.mu.Unlock()
		if now.Before(bt) {
			continue // bloqueada: intocable
		}
		if fa == 0 && now.Sub(vi) > loginBlockDuration {
			delete(l.att, k)
			continue
		}
		vivas = append(vivas, viva{key: k, visto: vi, failures: fa})
	}
	if len(l.att) <= loginMaxKeys {
		return
	}
	sort.Slice(vivas, func(i, j int) bool {
		if vivas[i].failures != vivas[j].failures {
			return vivas[i].failures < vivas[j].failures
		}
		return vivas[i].visto.Before(vivas[j].visto)
	})
	for _, v := range vivas {
		if len(l.att) <= loginMaxKeys {
			return
		}
		delete(l.att, v.key)
	}
}

// success resetea los fallos consecutivos de la clave.
func (l *loginLimiter) success(key string) {
	l.mu.Lock()
	a, ok := l.att[key]
	l.mu.Unlock()
	if !ok {
		return
	}
	a.mu.Lock()
	a.failures = 0
	a.blockedTo = time.Time{}
	a.mu.Unlock()
}

// failure anota un fallo; tras loginBlockAfter consecutivos, bloquea 15 min.
//
// No refresca 'visto': el handler siempre llama antes a allow, que ya lo ha
// hecho, y failure ni siquiera da de alta la clave si no existe. Refrescar aquí
// era una línea que ningún gate podía tumbar.
func (l *loginLimiter) failure(key string, now time.Time) {
	l.mu.Lock()
	a, ok := l.att[key]
	l.mu.Unlock()
	if !ok {
		return
	}
	a.mu.Lock()
	a.failures++
	if a.failures >= loginBlockAfter {
		a.blockedTo = now.Add(loginBlockDuration)
		a.failures = 0 // tras el bloqueo, la cuenta vuelve a cero
	}
	a.mu.Unlock()
}

// argonSem limita las verificaciones argon2 concurrentes (cada Verify usa
// ~64 MiB; el unit tiene MemoryMax=256M). Máximo 2 en vuelo.
var argonSem = make(chan struct{}, 2)

// loginKey — clave del limiter: IP del cliente + usuario.
func loginKey(r *http.Request, user string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host + "|" + user
}

// login — POST /api/login {user, password} → {user, role} + cookie.
// Si el usuario tiene 2FA activo, NO crea sesión: responde 200 con
// {twofa_required:true, pending:"<token firmado>"} y el front pide el código.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.integratedBlock(w) {
		return
	}
	var body struct {
		User     string `json:"user"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	key := loginKey(r, body.User)
	now := time.Now()
	if ok, retry := s.loginLimiter.allow(key, now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "demasiados intentos de login; inténtalo más tarde")
		return
	}
	// Semáforo argon2: serializar verificaciones para acotar la memoria.
	argonSem <- struct{}{}
	role, err := s.users.Verify(r.Context(), body.User, body.Password)
	<-argonSem
	if err != nil {
		s.loginLimiter.failure(key, now)
		writeErr(w, http.StatusUnauthorized, "bad_credentials", "usuario o contraseña incorrectos")
		return
	}
	// 2FA activo → no crear sesión aún; entregar un token pendiente firmado.
	if s.require2FA(r.Context(), body.User) {
		pending, perr := s.auth.SignPending(body.User)
		if perr != nil {
			writeErr(w, http.StatusInternalServerError, "session_error", "no se pudo preparar el segundo factor")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"user":           body.User,
			"role":           role,
			"twofa_required": true,
			"pending":        pending,
		})
		return
	}
	s.loginLimiter.success(key)
	cookie, err := s.auth.CreateSession(r.Context(), body.User)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "session_error", "no se pudo crear la sesión")
		return
	}
	http.SetCookie(w, cookie)
	writeJSON(w, http.StatusOK, map[string]string{"user": body.User, "role": role})
}

// login2FA — POST /api/login/2fa {pending, code} → {user, role} + cookie.
// Valida el token pendiente firmado y el código TOTP o recovery, y crea la
// sesión. Un código TOTP erróneo no consume el pending (se puede reintentar);
// un recovery code válido SÍ se gasta.
func (s *Server) login2FA(w http.ResponseWriter, r *http.Request) {
	if s.integratedBlock(w) {
		return
	}
	var body struct {
		Pending string `json:"pending"`
		Code    string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user, ok := s.auth.VerifyPending(body.Pending)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "pending_expired", "la sesión de segundo factor ha caducado; vuelve a introducir tu contraseña")
		return
	}
	key := loginKey(r, user)
	now := time.Now()
	if ok, retry := s.loginLimiter.allow(key, now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "demasiados intentos; inténtalo más tarde")
		return
	}
	// Código TOTP, o recovery code como alternativa.
	secret, err := s.users.TOTPSecret(r.Context(), user)
	if err != nil || secret == "" {
		writeErr(w, http.StatusUnauthorized, "bad_code", "código incorrecto")
		return
	}
	if s.validateTOTPOnce(r.Context(), user, secret, body.Code, now) {
		s.loginLimiter.success(key)
		s.finishLogin2FA(w, r, user)
		return
	}
	// Recovery code: hash y marcar gastado si existe.
	if s.useRecoveryCode(r.Context(), user, body.Code) {
		s.loginLimiter.success(key)
		s.finishLogin2FA(w, r, user)
		return
	}
	s.loginLimiter.failure(key, now)
	writeErr(w, http.StatusUnauthorized, "bad_code", "código incorrecto")
}

// finishLogin2FA crea la sesión y responde (paso común del login 2FA).
func (s *Server) finishLogin2FA(w http.ResponseWriter, r *http.Request, user string) {
	cookie, err := s.auth.CreateSession(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "session_error", "no se pudo crear la sesión")
		return
	}
	role, _ := s.users.RoleOf(r.Context(), user)
	http.SetCookie(w, cookie)
	writeJSON(w, http.StatusOK, map[string]string{"user": user, "role": role})
}

// require2FA — ¿el usuario tiene 2FA activo? (los que no existen → false).
func (s *Server) require2FA(ctx context.Context, user string) bool {
	enabled, err := s.users.TOTPEnabled(ctx, user)
	return err == nil && enabled
}

// validateTOTPOnce valida un código TOTP e impide su repetición (anti-replay,
// RFC 6238 §5.2): si el código coincide con un time-step ya consumido antes
// (p.ej. la misma petición repetida por un atacante que la capturó), lo
// rechaza aunque esté dentro de la ventana de tolerancia habitual. El avance
// del último step consumido es un UPDATE condicionado atómico, así que dos
// peticiones paralelas con el mismo código solo pueden colar una.
//
// Se usa solo en login2FA: es el único punto donde un código TOTP capturado
// permite crear una sesión nueva e independiente cada vez que se repite (el
// pending token no es de un solo uso, ver VerifyPending). my2FAConfirm y
// my2FADisable no lo necesitan: ambos exigen sesión ya autenticada y son
// idempotentes tras el primer éxito (already_enabled / not_enabled bloquean
// cualquier repetición con sentido, con o sin anti-replay del código).
func (s *Server) validateTOTPOnce(ctx context.Context, user, secret, code string, now time.Time) bool {
	lastStep, err := s.users.TOTPLastStep(ctx, user)
	if err != nil {
		return false
	}
	ok, step := totp.ValidateReplaySafe(code, secret, now, lastStep)
	if !ok {
		return false
	}
	advanced, err := s.users.AdvanceTOTPStep(ctx, user, step)
	return err == nil && advanced
}

// useRecoveryCode — verifica y gasta un recovery code (hash SHA-256).
func (s *Server) useRecoveryCode(ctx context.Context, user, code string) bool {
	hash := totp.RecoveryHash(totp.NormalizeRecovery(code))
	used, err := s.users.UseRecoveryCode(ctx, user, hash)
	return err == nil && used
}

// logout — POST /api/logout → 204. Invalida la sesión.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(auth.CookieName); err == nil {
		s.auth.DestroySession(r.Context(), c.Value)
	}
	http.SetCookie(w, s.auth.ExpiredCookie())
	w.WriteHeader(http.StatusNoContent)
}

// me — GET /api/me → {user, role, language, display_name, email, avatar}
// (401 ya lo da el middleware).
func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	lang := "auto"
	displayName, email, avatar := "", "", ""
	if u, err := s.users.Get(r.Context(), auth.UserFromContext(r.Context())); err == nil {
		lang = u.Language
		displayName = u.DisplayName
		email = u.Email
		avatar = u.Avatar
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"user":         auth.UserFromContext(r.Context()),
		"role":         auth.RoleFromContext(r.Context()),
		"language":     lang,
		"display_name": displayName,
		"email":        email,
		"avatar":       avatar,
	})
}

// putMyProfile — PUT /api/me/profile {display_name, email} → 204.
func (s *Server) putMyProfile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DisplayName string `json:"display_name"`
		Email       string `json:"email"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	if err := s.users.SetProfile(r.Context(), user, body.DisplayName, body.Email); err != nil {
		if errors.Is(err, users.ErrInvalidEmail) {
			writeErr(w, http.StatusBadRequest, "invalid_email", err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// putMyLanguage — PUT /api/me/language {language} → 204.
// El idioma del usuario vive en BD (fuente de verdad); el front lo espeja.
func (s *Server) putMyLanguage(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Language string `json:"language"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	if err := s.users.SetLanguage(r.Context(), user, body.Language); err != nil {
		if errors.Is(err, users.ErrInvalidLang) {
			writeErr(w, http.StatusBadRequest, "invalid_language", err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// changeMyPassword — POST /api/me/password {current, new} → 204.
// Cierra el resto de sesiones del usuario (la actual sobrevive).
func (s *Server) changeMyPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	// Limitado como el login (#382): con una sesión se podía probar la
	// contraseña actual sin freno, y cada intento ocupa el semáforo argon2 que
	// también usa el login. Clave aparte para no bloquear el login del usuario.
	key := "pw|" + loginKey(r, user)
	now := time.Now()
	if ok, retry := s.loginLimiter.allow(key, now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "demasiados intentos; inténtalo más tarde")
		return
	}
	// Mismo semáforo argon2 que en login: acota la memoria en verificaciones.
	argonSem <- struct{}{}
	_, err := s.users.Verify(r.Context(), user, body.Current)
	<-argonSem
	if err != nil {
		s.loginLimiter.failure(key, now)
		writeErr(w, http.StatusUnauthorized, "bad_credentials", "la contraseña actual no es correcta")
		return
	}
	s.loginLimiter.success(key)
	if err := s.users.SetPassword(r.Context(), user, body.New); err != nil {
		if errors.Is(err, users.ErrWeakPassword) {
			writeErr(w, http.StatusBadRequest, "weak_password", err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	// cerrar el resto de sesiones (mantener la actual)
	except := ""
	if c, err := r.Cookie(auth.CookieName); err == nil {
		if token, _, found := strings.Cut(c.Value, "|"); found {
			except = token
		}
	}
	if err := s.auth.DestroyUserSessions(r.Context(), user, except); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.audit(r, "user.password", user, nil)
	w.WriteHeader(http.StatusNoContent)
}

// my2FAStatus — GET /api/me/2fa → {enabled}.
func (s *Server) my2FAStatus(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	enabled, err := s.users.TOTPEnabled(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": enabled})
}

// my2FASetup — POST /api/me/2fa/setup → {secret, otpauth, qr}.
// Genera un secreto NUEVO (invalida cualquier setup previo sin confirmar),
// lo guarda como provisional (totp_enabled=0) y devuelve el QR.
func (s *Server) my2FASetup(w http.ResponseWriter, r *http.Request) {
	user := auth.UserFromContext(r.Context())
	// Con el 2FA activo, SetTOTPSecret lo apagaba (totp_enabled=0) sin pedir
	// código: una sesión robada se lo quitaba de encima saltándose
	// my2FADisable (#378). Para cambiar de app hay que desactivarlo antes.
	enabled, err := s.users.TOTPEnabled(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if enabled {
		writeErr(w, http.StatusConflict, "already_enabled",
			"la verificación en dos pasos ya está activa; desactívala antes de configurarla de nuevo")
		return
	}
	secret, err := totp.Secret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "totp_error", err.Error())
		return
	}
	if err := s.users.SetTOTPSecret(r.Context(), user, secret); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	uri, err := totp.URI(secret, user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "totp_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":  secret,
		"otpauth": uri,
		"qr":      qrDataURL(uri),
	})
}

// my2FAConfirm — POST /api/me/2fa/confirm {code} → {recovery_codes}.
// Activa el 2FA si el código coincide con el secreto provisional y genera los
// recovery codes (entregados UNA vez). Si ya estaba activo, no cambia nada.
func (s *Server) my2FAConfirm(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	enabled, err := s.users.TOTPEnabled(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if enabled {
		writeErr(w, http.StatusConflict, "already_enabled", "la verificación en dos pasos ya está activa")
		return
	}
	secret, err := s.users.TOTPSecret(r.Context(), user)
	if err != nil || secret == "" {
		writeErr(w, http.StatusBadRequest, "no_setup", "inicia primero la configuración (setup)")
		return
	}
	if !totp.Validate(strings.TrimSpace(body.Code), secret, time.Now()) {
		writeErr(w, http.StatusUnauthorized, "bad_code", "código incorrecto")
		return
	}
	if err := s.users.TOTPActivate(r.Context(), user); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.audit(r, "user.2fa_enable", user, nil)
	// Generar y guardar recovery codes (10), devolverlos en claro una vez.
	codes := []string{}
	if err := s.users.ClearRecoveryCodes(r.Context(), user); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	for i := 0; i < 10; i++ {
		code, err := totp.RecoveryCode()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "totp_error", err.Error())
			return
		}
		if err := s.users.AddRecoveryCode(r.Context(), user, totp.RecoveryHash(code)); err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		codes = append(codes, code)
	}
	writeJSON(w, http.StatusOK, map[string]any{"codes": codes})
}

// my2FADisable — POST /api/me/2fa/disable {code} → 204.
// Requiere un código TOTP válido actual (o un recovery code) para desactivar.
func (s *Server) my2FADisable(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	enabled, err := s.users.TOTPEnabled(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if !enabled {
		writeErr(w, http.StatusBadRequest, "not_enabled", "la verificación en dos pasos no está activa")
		return
	}
	if !s.checkOwnCode(w, r, user, body.Code) {
		return
	}
	if err := s.users.TOTPDisable(r.Context(), user); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	s.audit(r, "user.2fa_disable", user, nil)
	w.WriteHeader(http.StatusNoContent)
}

// my2FARecovery — POST /api/me/2fa/recovery → {codes}.
// Regenera los recovery codes (solo con 2FA activo). Los anteriores se borran.
//
// Es POST y no GET porque DESTRUYE los diez códigos anteriores, y un GET
// destructivo cae justo en el único hueco que deja la defensa CSRF de la casa
// (#345): csrfGuard está apagado salvo que se active CSRF_CHECK, así que lo que
// protege de verdad es el SameSite=Lax de la cookie, y Lax tiene exactamente una
// excepción, la navegación de nivel superior con método seguro. MEDIDO sobre la
// versión GET: con CSRF_CHECK=1 y un Origin ajeno el GET pasaba con 200 mientras
// el POST equivalente daba 403. Seguir un enlace bastaba para dejar al usuario
// con diez códigos que nunca ha visto y una hoja impresa que ya no sirve.
//
// No se puede ofrecer un GET que los lea sin regenerarlos: se guardan como
// hash SHA-256 y no hay forma de recuperarlos.
func (s *Server) my2FARecovery(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	user := auth.UserFromContext(r.Context())
	enabled, err := s.users.TOTPEnabled(r.Context(), user)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	if !enabled {
		writeErr(w, http.StatusBadRequest, "not_enabled", "la verificación en dos pasos no está activa")
		return
	}
	// Códigos nuevos = acceso sin el móvil para siempre: pide el segundo
	// factor igual que desactivarlo (#378).
	if !s.checkOwnCode(w, r, user, body.Code) {
		return
	}
	if err := s.users.ClearRecoveryCodes(r.Context(), user); err != nil {
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	codes := []string{}
	for i := 0; i < 10; i++ {
		code, err := totp.RecoveryCode()
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "totp_error", err.Error())
			return
		}
		if err := s.users.AddRecoveryCode(r.Context(), user, totp.RecoveryHash(code)); err != nil {
			writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
			return
		}
		codes = append(codes, code)
	}
	writeJSON(w, http.StatusOK, map[string]any{"codes": codes})
}

// admin2FADisable — DELETE /api/users/{name}/2fa → 204 (admin).
// Desactiva el 2FA de otro usuario sin necesidad de su código (reset).
func (s *Server) admin2FADisable(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.users.TOTPDisable(r.Context(), name); err != nil {
		if errors.Is(err, users.ErrNotFound) {
			writeErr(w, http.StatusNotFound, "not_found", err.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, "db_error", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// qrDataURL genera un QR en data:image/png;base64 para el autenticador.
func qrDataURL(otpauth string) string {
	png, err := qrcode.Encode(otpauth, qrcode.Medium, 240)
	if err != nil {
		return "" // sin QR: el front ofrece pegar la clave otpauth manualmente
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

// checkOwnCode — exige un código TOTP (anti-replay) o de recuperación del
// propio usuario para gestionar su 2FA. Limitado como el login, con una clave
// aparte para que los fallos aquí no bloqueen el login del usuario. false =
// respuesta ya escrita.
func (s *Server) checkOwnCode(w http.ResponseWriter, r *http.Request, user, code string) bool {
	key := "2fa|" + loginKey(r, user)
	now := time.Now()
	if ok, retry := s.loginLimiter.allow(key, now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "demasiados intentos; inténtalo más tarde")
		return false
	}
	secret, err := s.users.TOTPSecret(r.Context(), user)
	if err == nil && secret != "" &&
		(s.validateTOTPOnce(r.Context(), user, secret, strings.TrimSpace(code), now) ||
			s.useRecoveryCode(r.Context(), user, code)) {
		s.loginLimiter.success(key)
		return true
	}
	s.loginLimiter.failure(key, now)
	writeErr(w, http.StatusUnauthorized, "bad_code", "código incorrecto")
	return false
}
