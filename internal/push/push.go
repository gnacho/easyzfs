// Package push — sender Web Push (VAPID + webpush-go) con catálogo i18n ES/EN
// compuesto server-side. Reglas (skill web-push-alerts):
//   - El texto final (ES/EN) se compone aquí según push_subscriptions.lang del
//     dispositivo; el service worker solo pinta lo que llega.
//   - 404/410 del push service = suscripción muerta: DELETE en el mismo envío.
//     429/5xx: solo log (se conserva la fila).
//   - El endpoint es un secreto (capability URL): nunca se loguea completo,
//     solo una huella (hash truncado).
//   - Payload < 4 KB, sin datos sensibles; urgency "high" solo críticas.
//   - Modo demo: NUNCA se envía push real; solo log.
package push

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"easyzfs/internal/config"
)

// Hub — lo mínimo que el sender necesita del hub SSE: saber si un usuario
// tiene la app ABIERTA (conexión SSE activa) para no duplicar avisos.
type Hub interface {
	UserActive(userID string) bool
}

// Alert — datos de la alerta a notificar (kind estructurado + params).
type Alert struct {
	Level  string         // "info" | "warn" | "crit"
	Source string         // "pool.tank", "disk.sda"…
	Target string         // "pools:tank", "disks:sda", "tasks", "settings"…
	Kind   string         // pool_capacity | pool_status | scrub_errors | disk_temp | smart_status
	Params map[string]any // parámetros de interpolación del catálogo i18n
}

// subscription — fila de push_subscriptions (endpoint = secreto).
type subscription struct {
	id       int64
	userID   string
	endpoint string
	p256dh   string
	auth     string
	lang     string
	origin   string // origin del navegador al suscribir (para URLs absolutas)
}

// Sender envía notificaciones Web Push. Best-effort: Notify nunca devuelve
// error al llamador (la alerta ya está en BD y emitida por SSE).
type Sender struct {
	cfg    *config.Config
	db     *sql.DB
	hub    Hub
	client *http.Client                               // inyectable en tests
	sleep  func(ctx context.Context, d time.Duration) // espera entre reintentos (inyectable en tests)

	vaciando   map[string]bool // usuarios cuya cola se está vaciando (drainQueue)
	vaciandoMu sync.Mutex
}

// New crea el sender. Si !cfg.PushEnabled() queda inerte (Notify no hace nada).
func New(cfg *config.Config, db *sql.DB, h Hub) *Sender {
	return &Sender{
		cfg: cfg, db: db, hub: h,
		client: &http.Client{
			Timeout: 15 * time.Second,
			// Sin redirecciones (#371). El endpoint lo pone cualquier usuario
			// autenticado, no solo el admin, y un 307 desde un HTTPS externo
			// llevaba el POST a http://<LAN>. Ningún servicio push real
			// redirige: contestan ellos mismos (RFC 8030 §5).
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		sleep:    esperaReal,
		vaciando: map[string]bool{},
	}
}

// esperaReal — espera por defecto entre reintentos, cancelable con ctx.
func esperaReal(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// --- operaciones de suscripción (usadas por los endpoints HTTP) ---

// Subscribe — upsert por endpoint: re-suscripciones y rotaciones actualizan
// la fila; también reasigna user_id (dos usuarios que comparten navegador).
// lang u origin vacíos (p. ej. el re-POST espontáneo de pushsubscriptionchange,
// que no conoce el idioma ni el origin) NO pisan lo guardado: se conserva lo de
// la fila.
func (s *Sender) Subscribe(ctx context.Context, userID, endpoint, p256dh, auth, lang, origin, userAgent string) error {
	if lang == "" && origin == "" {
		// Re-POST espontáneo (pushsubscriptionchange del SW): no tocar lang ni
		// origin — insert cae a los DEFAULT, upsert conserva los existentes.
		_, err := s.db.ExecContext(ctx, `
			INSERT INTO push_subscriptions(user_id, endpoint, p256dh, auth, user_agent, updated_at)
			VALUES (?,?,?,?,?,datetime('now'))
			ON CONFLICT(endpoint) DO UPDATE SET
			  user_id=excluded.user_id, p256dh=excluded.p256dh, auth=excluded.auth,
			  user_agent=excluded.user_agent, updated_at=datetime('now')`,
			userID, endpoint, p256dh, auth, userAgent)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO push_subscriptions(user_id, endpoint, p256dh, auth, lang, origin, user_agent, updated_at)
		VALUES (?,?,?,?,COALESCE(NULLIF(?,''),'es'),?,?,datetime('now'))
		ON CONFLICT(endpoint) DO UPDATE SET
		  user_id=excluded.user_id, p256dh=excluded.p256dh, auth=excluded.auth,
		  lang=COALESCE(NULLIF(excluded.lang,''), push_subscriptions.lang),
		  origin=COALESCE(NULLIF(excluded.origin,''), push_subscriptions.origin),
		  user_agent=excluded.user_agent, updated_at=datetime('now')`,
		userID, endpoint, p256dh, auth, lang, origin, userAgent)
	return err
}

// Unsubscribe borra la suscripción SOLO si pertenece al usuario de la sesión.
func (s *Sender) Unsubscribe(ctx context.Context, userID, endpoint string) error {
	_, err := s.db.ExecContext(ctx,
		"DELETE FROM push_subscriptions WHERE endpoint=? AND user_id=?", endpoint, userID)
	return err
}

// --- envío ---

// Notify envía la alerta a las suscripciones que proceda. Filtros por usuario:
//   - Preferencias: tipo deshabilitado en notification_preferences → se omite.
//   - Quiet hours: warn/info dentro de la ventana → se encola en
//     notification_queue (la vacía RunQueue al terminar la ventana);
//     crit atraviesa el silencio SIEMPRE (decisión deliberada).
//   - No duplicar: push SOLO a usuarios SIN conexión SSE activa, EXCEPTO
//     level=crit que se envía siempre.
//
// Cada suscripción se envía por su cuenta: la que tarda o pide esperar no
// retrasa a las demás. Vuelve cuando han acabado todas y nunca propaga errores.
func (s *Sender) Notify(ctx context.Context, a Alert) {
	if s.cfg.Demo {
		// Modo demo: sin push real, jamás. La alerta ya llega in-app por SSE.
		log.Printf("push: demo: alerta %s/%s no enviada (solo log)", a.Kind, a.Source)
		return
	}
	if !s.cfg.PushEnabled() {
		return // push desactivado (aviso ya emitido al arrancar)
	}
	subs, err := s.list(ctx)
	if err != nil {
		log.Printf("push: listar suscripciones: %v", err)
		return
	}
	// Preferencias y quiet hours se evalúan UNA vez por usuario (un usuario
	// puede tener N dispositivos suscritos).
	type decision struct{ omitir, encolado bool }
	decisiones := map[string]decision{}
	var envios sync.WaitGroup
	defer envios.Wait()
	for _, sub := range subs {
		d, ok := decisiones[sub.userID]
		if !ok {
			// Las críticas (level=crit) atraviesan SIEMPRE las preferencias
			// por tipo: el preset "Ninguna" no puede silenciar un pool
			// FAULTED o errores de datos.
			if a.Level != "crit" && !s.prefEnabled(ctx, sub.userID, a.Kind) {
				d.omitir = true
			} else if a.Level != "crit" && s.inQuietHours(ctx, sub.userID, time.Now()) {
				if err := s.enqueue(ctx, sub.userID, a); err != nil {
					log.Printf("push: encolar alerta %s de %s: %v", a.Kind, sub.userID, err)
				}
				d.encolado = true
			}
			decisiones[sub.userID] = d
		}
		if d.omitir || d.encolado {
			continue
		}
		if a.Level != "crit" && s.hub != nil && s.hub.UserActive(sub.userID) {
			continue // la app está abierta y ya lo ve por SSE: no duplicar
		}
		envios.Go(func() { s.sendTo(ctx, sub, a) })
	}
}

// list carga todas las suscripciones (una por dispositivo/navegador).
func (s *Sender) list(ctx context.Context) ([]subscription, error) {
	rows, err := s.db.QueryContext(ctx,
		"SELECT id, user_id, endpoint, p256dh, auth, lang, origin FROM push_subscriptions")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []subscription
	for rows.Next() {
		var sub subscription
		if err := rows.Scan(&sub.id, &sub.userID, &sub.endpoint, &sub.p256dh, &sub.auth, &sub.lang, &sub.origin); err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// maxIntentos — intentos totales por envío (1 inicial + 2 reintentos) para
// errores transitorios (429/5xx y fallos de red).
const maxIntentos = 3

// maxRetryAfter — tope de la espera que puede pedir el servicio. El endpoint
// lo pone el navegador de cada usuario, así que la cabecera no es de fiar.
const maxRetryAfter = 10 * time.Minute

// sendTo compone el payload en el idioma del dispositivo y lo envía cifrado.
// Ciclo de vida (skill web-push-alerts):
//   - 404/410 → DELETE inmediato, sin reintento: la suscripción no resucita.
//   - 429/5xx y errores de red → reintento con backoff exponencial + jitter
//     (máx. maxIntentos); Retry-After del servicio se respeta como espera
//     mínima, hasta maxRetryAfter.
//   - 400/401/403/413 → bug nuestro (VAPID/payload): log sin endpoint, sin retry.
func (s *Sender) sendTo(ctx context.Context, sub subscription, a Alert) {
	payload, err := json.Marshal(composePayload(sub.lang, sub.origin, a))
	if err != nil {
		log.Printf("push: marshal payload (sub %s): %v", fp(sub.endpoint), err)
		return
	}
	opts := &webpush.Options{
		HTTPClient:      s.client,
		Subscriber:      s.cfg.VAPIDSubject,
		VAPIDPublicKey:  s.cfg.VAPIDPublicKey,
		VAPIDPrivateKey: s.cfg.VAPIDPrivateKey,
		Topic:           pushTopic(a.Kind, a.Source), // coalescing en tránsito (#426)
		TTL:             ttlFor(a.Level),
	}
	if a.Level == "crit" {
		opts.Urgency = webpush.UrgencyHigh // 'high' SOLO críticas
	}
	ws := &webpush.Subscription{
		Endpoint: sub.endpoint,
		Keys:     webpush.Keys{P256dh: sub.p256dh, Auth: sub.auth},
	}
	backoff := 1 * time.Second
	for intento := 1; ; intento++ {
		resp, err := webpush.SendNotificationWithContext(ctx, payload, ws, opts)
		if err != nil {
			// Fallo de red/timeout (el http.Client ya tiene timeout): transitorio.
			if intento < maxIntentos {
				s.sleep(ctx, jitter(backoff))
				backoff *= 2
				continue
			}
			log.Printf("push: envío a sub %s falló %d veces: %v", fp(sub.endpoint), intento, redactEndpoint(err, sub.endpoint))
			return
		}
		status := resp.StatusCode
		var retryAfter time.Duration
		if status == http.StatusTooManyRequests || status >= 500 {
			retryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		}
		resp.Body.Close()
		switch {
		case status == http.StatusNotFound || status == http.StatusGone:
			// Suscripción muerta: no resucita jamás → borrar en el mismo envío.
			if _, err := s.db.ExecContext(ctx,
				"DELETE FROM push_subscriptions WHERE id=?", sub.id); err != nil {
				log.Printf("push: borrar suscripción muerta %s: %v", fp(sub.endpoint), err)
			}
			return
		case status == http.StatusTooManyRequests || status >= 500:
			if intento < maxIntentos {
				// Retry-After manda como espera mínima sobre el backoff.
				espera := max(jitter(backoff), min(retryAfter, maxRetryAfter))
				s.sleep(ctx, espera)
				backoff *= 2
				continue
			}
			log.Printf("push: servicio responde HTTP %d tras %d intentos (sub %s): se conserva la suscripción",
				status, intento, fp(sub.endpoint))
			return
		case status >= 300 && status < 400:
			log.Printf("push: HTTP %d (redirección, no se sigue) al enviar (sub %s)", status, fp(sub.endpoint))
			return
		case status >= 400:
			// 400/401/403/413: probablemente bug nuestro (VAPID/payload). Sin endpoint.
			log.Printf("push: HTTP %d al enviar (sub %s)", status, fp(sub.endpoint))
			return
		default:
			return // 2xx: entregado al push service
		}
	}
}

// pushTopic — cabecera Topic del mensaje push. Con topic, el push service
// SUSTITUYE el mensaje pendiente del mismo topic, TTL y Urgency incluidos
// (RFC 8030 §5.4). Antes era solo el kind, así que con el dispositivo sin
// conexión una crítica de temperatura de sda la pisaba un aviso de sdb y
// llegaba solo el aviso (#426). Ahora agrupa lo mismo que el tag de la
// notificación (kind:source): las repeticiones y escalados de UNA alerta se
// sustituyen entre sí, las de otro disco o pool no.
//
// El RFC exige como mucho 32 caracteres base64url (si no, 400), y un source
// como zed.<clase>.<pool>.<disco> lleva puntos y puede ser más largo: por eso
// se usa un resumen. 24 bytes en base64url sin relleno son 32 caracteres justos.
func pushTopic(kind, source string) string {
	sum := sha256.Sum256([]byte(kind + ":" + source))
	return base64.RawURLEncoding.EncodeToString(sum[:24])
}

// jitter — entre el 50% y el 100% de d (evita reintentos sincronizados).
func jitter(d time.Duration) time.Duration {
	return d/2 + time.Duration(rand.Int63n(int64(d/2)+1))
}

// parseRetryAfter — cabecera Retry-After en segundos o fecha HTTP; 0 si ausente
// o inválida.
func parseRetryAfter(h string) time.Duration {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0
	}
	if n, err := strconv.Atoi(h); err == nil {
		if n > 0 {
			return time.Duration(n) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

// fp — huella corta del endpoint para logs (el endpoint completo es secreto).
// redactEndpoint — el *url.Error de net/http lleva el endpoint entero, que es
// justo lo que fp() deja fuera del log (#393): se cambia por su huella.
func redactEndpoint(err error, endpoint string) error {
	if err == nil || endpoint == "" {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), endpoint, "sub:"+fp(endpoint)))
}

func fp(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])[:12]
}

// ttlFor — TTL acorde a la vigencia (tabla de la skill): 1 h para críticas
// (una alerta de "caída" con horas de retraso ya no sirve) y 6 h para el resto.
func ttlFor(level string) int {
	if level == "crit" {
		return 3600
	}
	return 21600
}

// urlFor — destino navegable derivado de alert.target (router por hash de la SPA).
func urlFor(target string) string {
	base, _, _ := strings.Cut(target, ":")
	switch base {
	case "pools", "disks", "tasks", "settings":
		return "/#/" + base
	default:
		return "/"
	}
}

// absoluteURL — convierte la URL relativa de destino en absoluta con el origin
// guardado del dispositivo (Declarative Web Push exige notification.navigate
// absoluta; fallback a relativa si el origin está vacío o es inválido).
func absoluteURL(origin, rel string) string {
	if origin == "" {
		return rel
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return rel
	}
	return strings.TrimSuffix(origin, "/") + rel
}

// payload — híbrido: campos planos (title/body/url/tag) para el handler push
// del SW + bloque Declarative Web Push (web_push/notification) que Safari/iOS
// 18.4+ procesa sin ejecutar el SW. < 4 KB y sin datos sensibles.
type payload struct {
	Title        string         `json:"title"`
	Body         string         `json:"body"`
	Tag          string         `json:"tag"` // coalescing en el dispositivo (renotify)
	URL          string         `json:"url"`
	Level        string         `json:"level"`
	WebPush      int            `json:"web_push"` // magic number Declarative Web Push
	Notification map[string]any `json:"notification"`
}

// composePayload — texto final ES/EN según el idioma del dispositivo. url y
// notification.navigate van absolutas cuando la suscripción guardó su origin.
func composePayload(lang, origin string, a Alert) payload {
	title, body := catalog(lang, a.Kind, a.Params)
	url := absoluteURL(origin, urlFor(a.Target))
	return payload{
		Title:   title,
		Body:    body,
		Tag:     a.Kind + ":" + a.Source,
		URL:     url,
		Level:   a.Level,
		WebPush: 8030,
		Notification: map[string]any{
			"title":    title,
			"body":     body,
			"navigate": url,
		},
	}
}
