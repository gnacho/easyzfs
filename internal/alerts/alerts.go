// Package alerts — generación de alertas por umbrales (capacidad, temperatura,
// SMART, scrub con errores) en la tabla alerts + evento SSE alert.new.
// Dedupe: por (source, kind) si hay kind (el mensaje con contadores volátiles
// se refresca en la alerta activa); por (source, message) en alertas legado.
package alerts

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"easyzfs/internal/channels"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
	"easyzfs/internal/notifier"
	"easyzfs/internal/push"
	"easyzfs/internal/settings"
	"easyzfs/internal/webhook"
)

// Alerter evalúa umbrales y persiste/emite alertas.
type Alerter struct {
	db   *sql.DB
	hub  *hub.Hub
	st   *settings.Store
	push *push.Sender      // puede ser nil (push no configurado)
	wh   *webhook.Notifier // puede ser nil (webhook desactivado)
	// mail — atómico porque es el ÚNICO de estos que cambia en caliente:
	// applyMailer (httpapi) lo sustituye cada vez que un admin guarda o borra
	// el canal email, mientras los colectores lanzan alertas (#362). nil =
	// email desactivado. push, wh y ch solo se fijan en main ANTES de que
	// arranquen los colectores; si alguno pasa a cambiarse en caliente,
	// necesita el mismo trato.
	mail atomic.Pointer[notifier.Mailer]
	ch   *channels.Client // puede ser nil (ntfy/gotify/syslog desactivados)

	// poolMissingAfter — ventana para alertar de pool conocido no importado
	// (#136). 0 = default (5 min).
	poolMissingAfter time.Duration

	// present — pools de la última lectura de zpool list. MissingPools los
	// descarta aunque known_pools no se haya podido actualizar (p. ej. con la
	// base de datos en solo lectura): un pool importado nunca sale como perdido.
	presentMu sync.RWMutex
	present   map[string]bool

	// importable — lista los pools que 'zpool import' encuentra. Un pool
	// conocido que falta y no está en ella no se puede importar: sus discos
	// no están o se destruyó. nil = sin comprobación (se asume importable).
	importable   func(ctx context.Context) ([]string, error)
	importMu     sync.Mutex
	importNames  map[string]bool
	importAt     time.Time
	importFailed bool
}

// importableTTL — 'zpool import' recorre todos los discos: se repite como
// mucho cada dos minutos, y solo si falta algún pool conocido.
const importableTTL = 2 * time.Minute

// New crea el Alerter.
func New(d *sql.DB, h *hub.Hub, st *settings.Store) *Alerter {
	return &Alerter{db: d, hub: h, st: st}
}

// SetPush conecta el sender Web Push (opcional; nil = sin notificaciones push).
func (a *Alerter) SetPush(s *push.Sender) { a.push = s }

// SetWebhook conecta el notificador de webhook saliente (opcional; nil = sin
// webhook). El notifier ya arranca su worker al crearse; aquí solo se enlaza.
func (a *Alerter) SetWebhook(w *webhook.Notifier) { a.wh = w }

// SetEmail conecta el canal de email (opcional; nil = sin email).
// Seguro con alertas en vuelo: ver el campo mail.
func (a *Alerter) SetEmail(m *notifier.Mailer) { a.mail.Store(m) }

// SetChannels conecta los canales ntfy/gotify/syslog (opcional; nil = sin ellos).
func (a *Alerter) SetChannels(c *channels.Client) { a.ch = c }

// SetPoolMissingAfter fija la ventana de detección de pools no importados
// (#136); 0 o negativo restaura el default (5 min).
func (a *Alerter) SetPoolMissingAfter(d time.Duration) {
	if d <= 0 {
		a.poolMissingAfter = 5 * time.Minute
		return
	}
	a.poolMissingAfter = d
}

// SetImportable conecta la lista de pools importables ('zpool import').
func (a *Alerter) SetImportable(fn func(ctx context.Context) ([]string, error)) {
	a.importable = fn
}

// importableSet devuelve los pools que se pueden importar, con caché. ok=false
// si no se pudo comprobar: entonces todo pool que falta cuenta como importable.
func (a *Alerter) importableSet(ctx context.Context) (map[string]bool, bool) {
	if a.importable == nil {
		return nil, false
	}
	a.importMu.Lock()
	defer a.importMu.Unlock()
	if !a.importAt.IsZero() && time.Since(a.importAt) < importableTTL {
		return a.importNames, !a.importFailed
	}
	names, err := a.importable(ctx)
	a.importAt = time.Now()
	a.importFailed = err != nil
	a.importNames = make(map[string]bool, len(names))
	for _, n := range names {
		a.importNames[n] = true
	}
	return a.importNames, !a.importFailed
}

// ForgetPool deja de seguir un pool: lo quita de known_pools y reconoce su
// alerta de pool sin importar. Se llama al exportarlo o destruirlo desde la
// app y cuando el admin descarta un pool que ya no existe.
func (a *Alerter) ForgetPool(ctx context.Context, name string) error {
	if _, err := a.db.ExecContext(ctx, "DELETE FROM known_pools WHERE name=?", name); err != nil {
		return err
	}
	if _, err := a.db.ExecContext(ctx,
		"UPDATE alerts SET acked_at=? WHERE source=? AND kind='pool_missing' AND acked_at IS NULL",
		time.Now().UTC().Format(time.RFC3339), "pool."+name); err != nil {
		return err
	}
	a.importMu.Lock()
	a.importAt = time.Time{}
	a.importMu.Unlock()
	return nil
}

// Raise inserta una alerta sin metadatos estructurados (kind "").
func (a *Alerter) Raise(ctx context.Context, level, source, target, message string) {
	a.RaiseKind(ctx, level, source, target, message, "", nil)
}

// RaiseKind inserta una alerta y la emite por SSE. target es el destino
// navegable en la UI ("pools:tank", "disks:nvme1n1", "tasks", "settings"; ""
// si no aplica). kind+params son los metadatos estructurados (alerts.meta)
// que el sender push usa para componer el texto i18n; message sigue en
// español (compat UI).
//
// Dedupe: con kind != "" se deduplica por (source, kind) — NO por mensaje,
// porque el mensaje lleva contadores volátiles (p. ej. UDMA CRC que crece
// en cada pasada SMART): sin esto, un disco con tormenta CRC generaba una
// alerta + push NUEVA cada 10 min. Si ya existe una alerta activa del mismo
// (source, kind), se REFRESCA su mensaje/ts/meta (sin re-notificar push ni
// SSE: no es un evento nuevo). Con kind "" (legado) se deduplica por
// (source, message) como siempre.
//
// Excepción: si el refresco SUBE la gravedad (warn → crit), sí se notifica
// por todas las vías, con el mismo id. Antes el UPDATE reescribía el nivel en
// silencio, y lo que comparte (source, kind) entre niveles son justo los
// escalados: un disco que cruza el umbral crítico, un pool que pasa del aviso
// al crítico de capacidad. Medido: 62 → 65 °C dejaba la fila en crit con 0
// eventos alert.new (#364). Lo mismo cuando un pool cambia de estado sin
// cambiar de nivel (DEGRADED → SUSPENDED, crit los dos). Mismo nivel o más bajo sigue siendo un refresco
// callado (y el nivel guardado no baja), que es lo que evita el spam de
// contadores volátiles y de valores oscilando en un umbral.
func (a *Alerter) RaiseKind(ctx context.Context, level, source, target, message, kind string, params map[string]any) {
	meta := ""
	if kind != "" {
		if raw, err := json.Marshal(map[string]any{"kind": kind, "params": params}); err == nil {
			meta = string(raw)
		}
	}
	if kind != "" {
		var id int64
		var prev, prevMeta string
		var cleared sql.NullString
		err := a.db.QueryRowContext(ctx,
			"SELECT id, level, meta, cleared_at FROM alerts WHERE source=? AND kind=? AND acked_at IS NULL LIMIT 1",
			source, kind).Scan(&id, &prev, &prevMeta, &cleared)
		if err == nil && cleared.Valid {
			// La condición desapareció y ha vuelto (#398): episodio nuevo
			// sobre la misma fila. Se avisa y el nivel es el de ahora, no el
			// pico del episodio anterior.
			now := time.Now().UTC()
			if _, err := a.db.ExecContext(ctx,
				"UPDATE alerts SET ts=?, level=?, message=?, meta=?, cleared_at=NULL WHERE id=?",
				now.Format(time.RFC3339), level, message, meta, id); err != nil {
				log.Printf("alerts: reabrir: %v", err)
				return
			}
			a.notificar(id, now, level, source, target, message, kind, params)
			return
		}
		if err == nil {
			// Ya activa: refresca mensaje con los contadores actuales. El
			// nivel NO baja: la fila es un incidente sin reconocer y conserva
			// su pico. Si bajara, una temperatura oscilando en el umbral
			// (64-65-64-65 °C) haría crit-warn-crit y cada subida volvería a
			// notificar; así cada alerta avisa como mucho una vez por nivel.
			escala := gravedad(level) > gravedad(prev)
			if !escala {
				level = prev
			}
			// Un pool que cambia de estado sin cambiar de nivel (DEGRADED y
			// SUSPENDED son crit los dos) es una noticia nueva: perder la
			// última redundancia o quedarse sin E/S no puede llegar como un
			// refresco callado. Los estados no son contadores volátiles.
			// Igual un vdev: DEGRADED, FAULTED, UNAVAIL y REMOVED son crit.
			if cambiaEstado(kind, prevMeta, params) {
				escala = true
			}
			now := time.Now().UTC()
			if _, err := a.db.ExecContext(ctx,
				"UPDATE alerts SET ts=?, level=?, message=?, meta=? WHERE id=?",
				now.Format(time.RFC3339), level, message, meta, id); err != nil {
				log.Printf("alerts: refresh: %v", err)
				return
			}
			if escala {
				a.notificar(id, now, level, source, target, message, kind, params)
			}
			return
		}
		// Sin fila activa. Si el admin reconoció la última y la condición no
		// se ha despejado desde entonces, sigue silenciada (#368): se
		// refresca callada en vez de abrir otra y volver a notificar.
		if err == sql.ErrNoRows && silenciable[kind] {
			var prev, prevMeta string
			err := a.db.QueryRowContext(ctx,
				"SELECT id, level, meta FROM alerts WHERE source=? AND kind=? AND acked_at IS NOT NULL AND cleared_at IS NULL ORDER BY id DESC LIMIT 1",
				source, kind).Scan(&id, &prev, &prevMeta)
			if err == nil {
				// Una escalada no estaba en lo reconocido: alerta nueva y
				// aviso, como con una fila activa (#364).
				escala := gravedad(level) > gravedad(prev) || cambiaEstado(kind, prevMeta, params)
				if !escala {
					if gravedad(level) < gravedad(prev) {
						level = prev
					}
					if _, err := a.db.ExecContext(ctx,
						"UPDATE alerts SET ts=?, level=?, message=?, meta=? WHERE id=?",
						time.Now().UTC().Format(time.RFC3339), level, message, meta, id); err != nil {
						log.Printf("alerts: refresh reconocida: %v", err)
					}
					return
				}
			}
		}
	} else {
		var exists int
		err := a.db.QueryRowContext(ctx,
			"SELECT 1 FROM alerts WHERE source=? AND message=? AND acked_at IS NULL LIMIT 1",
			source, message).Scan(&exists)
		if err == nil {
			return // ya hay una idéntica activa
		}
	}
	now := time.Now().UTC()
	res, err := a.db.ExecContext(ctx,
		"INSERT INTO alerts(ts, level, source, target, message, meta, kind) VALUES (?,?,?,?,?,?,?)",
		now.Format(time.RFC3339), level, source, target, message, meta, kind)
	if err != nil {
		log.Printf("alerts: insert: %v", err)
		return
	}
	id, _ := res.LastInsertId()
	a.notificar(id, now, level, source, target, message, kind, params)
}

// silenciable - kinds con señal de "despejado" (clearKind/ClearKind). Para
// ellos, reconocer una alerta la silencia hasta que la condición se despeje
// (#368). Los sucesos sin esa señal (errores nuevos de vdev, scrub con
// errores, ereports de ZED) se quedarían callados para siempre, así que
// siguen como antes: tras el ack, el siguiente aviso abre alerta nueva.
var silenciable = map[string]bool{
	"pool_capacity": true, "pool_status": true, "pool_missing": true,
	"disk_temp": true, "smart_status": true, "vdev_state": true,
	"job_failed": true,
}

// clearKind — la condición de (source, kind) ya no se da: marca el fin del
// episodio en la fila activa, si la hay (#398), y en la reconocida que la
// silenciaba (#368). La fila activa sigue visible y sin reconocer; lo que
// cambia es que si la condición vuelve, se notifica.
func (a *Alerter) clearKind(ctx context.Context, source, kind string) {
	if _, err := a.db.ExecContext(ctx,
		"UPDATE alerts SET cleared_at=? WHERE source=? AND kind=? AND cleared_at IS NULL",
		time.Now().UTC().Format(time.RFC3339), source, kind); err != nil {
		log.Printf("alerts: clear %s/%s: %v", source, kind, err)
	}
}

// clearVdevStates - el pool está ONLINE, así que ninguno de sus vdevs sigue
// DEGRADED/FAULTED/...: despeja sus alertas vdev_state (las de ZED, fuente
// zed.<class>.<pool>[.<dev>]). Sin esto, el único despeje era un evento de
// vuelta a ONLINE del MISMO dev, que no llega si el disco se sustituye por
// otro; y como un ack silencia hasta el despeje (#368), un disco nuevo que
// reutilizara la etiqueta (sdX) y fallara habría llegado callado.
func (a *Alerter) clearVdevStates(ctx context.Context, pool string) {
	src := "zed.sysevent.fs.zfs.vdev_statechange." + pool
	if _, err := a.db.ExecContext(ctx,
		"UPDATE alerts SET cleared_at=? WHERE kind='vdev_state' AND cleared_at IS NULL "+
			"AND (source=? OR substr(source, 1, ?)=?)",
		time.Now().UTC().Format(time.RFC3339), src, len(src)+1, src+"."); err != nil {
		log.Printf("alerts: clear vdev_state %s: %v", pool, err)
	}
}

// ClearKind — versión exportada de clearKind para los colectores que saben
// cuándo termina una condición o que emiten sucesos sueltos (#456): con la
// fila despejada, el siguiente RaiseKind del mismo (source, kind) la reabre y
// notifica, en vez de refrescarla en silencio.
func (a *Alerter) ClearKind(ctx context.Context, source, kind string) {
	a.clearKind(ctx, source, kind)
}

// clearMargin — histéresis para dar por despejadas capacidad y temperatura:
// 5 puntos (o 5 °C) por debajo del umbral de aviso. Sin ella, un valor que
// oscila sobre el umbral notificaría en cada cruce.
const clearMargin = 5

// paramStatus — params.status del meta guardado de una alerta ("" si no hay).
func paramStatus(meta string) string {
	var m struct {
		Params struct {
			Status string `json:"status"`
			State  string `json:"state"`
		} `json:"params"`
	}
	if json.Unmarshal([]byte(meta), &m) != nil {
		return ""
	}
	if m.Params.Status != "" {
		return m.Params.Status
	}
	return m.Params.State
}

// cambiaEstado - la alerta guardada (prevMeta) y la nueva son de un pool o
// un vdev en estados distintos. Con el mismo nivel (todos crit) es igualmente
// una noticia: un vdev DEGRADED que pasa a FAULTED no puede llegar callado.
func cambiaEstado(kind, prevMeta string, params map[string]any) bool {
	switch kind {
	case "pool_status":
		return paramStatus(prevMeta) != fmt.Sprint(params["status"])
	case "vdev_state":
		return paramStatus(prevMeta) != fmt.Sprint(params["state"])
	}
	return false
}

// gravedad — orden de los niveles para detectar un escalado. Un nivel
// desconocido cuenta como el más bajo: nunca dispara una re-notificación.
func gravedad(level string) int {
	switch level {
	case "info":
		return 1
	case "warn":
		return 2
	case "crit":
		return 3
	}
	return 0
}

// notificar — todo lo que avisa a una persona de una alerta: SSE, webhook,
// email, canales y push. La usan la alerta nueva y el escalado (#364).
func (a *Alerter) notificar(id int64, now time.Time, level, source, target, message, kind string, params map[string]any) {
	a.hub.Publish("alert.new", map[string]any{
		"alert": model.Alert{ID: id, Ts: now, Level: level, Source: source, Target: target, Message: message},
	})
	// Webhook saliente (async, cola acotada + DLQ): encola y sigue.
	if a.wh != nil {
		a.wh.Notify(webhook.Event{
			ID: id, Ts: now, Level: level, Source: source, Target: target, Message: message,
		})
	}
	// Email: a los usuarios con email + tipo habilitado. Best-effort async.
	// Una sola lectura: la alerta usa el mismo mailer para todos sus
	// destinatarios aunque el canal se reconfigure a mitad del envío.
	if m := a.mail.Load(); m != nil && kind != "" {
		go a.notifyEmail(m, level, source, target, kind, params, now)
	}
	// Canales ntfy/gotify/syslog: un solo destino configurado por env, texto
	// compuesto en el idioma por defecto (es_ES). Best-effort async.
	if a.ch != nil && a.ch.Enabled() && kind != "" {
		go a.notifyChannels(level, source, target, kind, params, now)
	}
	// Push (app cerrada): fire-and-forget; el sender decide a quién y nunca falla.
	if a.push != nil && kind != "" {
		go a.push.Notify(context.Background(),
			push.Alert{Level: level, Source: source, Target: target, Kind: kind, Params: params})
	}
}

// notifyEmail envía la alerta por email a cada usuario con email configurado
// y el tipo habilitado. Compone el texto con el catálogo i18n del push
// (push.Compose) en el idioma del usuario; destinatario en bruto nunca se
// loguea. Modo best-effort: log y sigue.
func (a *Alerter) notifyEmail(m *notifier.Mailer, level, source, target, kind string, params map[string]any, ts time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := a.db.QueryContext(ctx,
		"SELECT user, email, language FROM users WHERE email != ''")
	if err != nil {
		log.Printf("alerts: email: listar destinatarios: %v", err)
		return
	}
	defer rows.Close()
	type dest struct {
		user, email, lang string
	}
	var dests []dest
	for rows.Next() {
		var d dest
		if err := rows.Scan(&d.user, &d.email, &d.lang); err != nil {
			log.Printf("alerts: email: scan: %v", err)
			return
		}
		dests = append(dests, d)
	}
	if err := rows.Err(); err != nil {
		log.Printf("alerts: email: %v", err)
		return
	}
	for _, d := range dests {
		if !a.emailTypeEnabled(ctx, d.user, kind) {
			continue
		}
		title, body := push.Compose(d.lang, kind, params)
		if err := m.Send(ctx, []string{d.email}, d.lang, notifier.Alert{
			Level: level, Source: source, Target: target, Timestamp: ts,
		}, title, body); err != nil {
			log.Printf("alerts: email a usuario %s: %v", d.user, err)
		}
	}
}

// notifyChannels envía la alerta a los canales genéricos (ntfy/gotify/syslog).
// Texto compuesto con el catálogo i18n del push en español por defecto; los
// canales son de infraestructura (un destino), no por usuario.
func (a *Alerter) notifyChannels(level, source, target, kind string, params map[string]any, ts time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	title, body := push.Compose("es", kind, params)
	prefix := ""
	switch level {
	case "crit":
		prefix = "🔴 "
	case "warn":
		prefix = "🟠 "
	default:
		prefix = "🔵 "
	}
	a.ch.Send(ctx, prefix+title, fmt.Sprintf("[%s] %s", level, body))
}

// emailTypeEnabled — ¿el usuario tiene habilitado este tipo de alerta por
// email? Reutiliza notification_preferences (misma tabla que el push); sin
// fila = habilitado (default true).
func (a *Alerter) emailTypeEnabled(ctx context.Context, userID, tipo string) bool {
	var enabled int
	err := a.db.QueryRowContext(ctx,
		"SELECT enabled FROM notification_preferences WHERE user_id=? AND tipo=?",
		userID, push.PrefTipo(tipo)).Scan(&enabled) // eventos ZFS: su grupo (#454)
	if err != nil {
		return true // sql.ErrNoRows u otro error: default habilitado
	}
	return enabled != 0
}

// EvaluatePools aplica umbrales de capacidad y scrub con errores.
func (a *Alerter) EvaluatePools(ctx context.Context, pools []model.Pool) {
	st, err := a.st.Load(ctx)
	if err != nil {
		st = settings.Defaults()
	}
	for _, p := range pools {
		// OJO: la falta de tamaño NO puede cortar la iteración. 'zpool list'
		// devuelve size/alloc como "-" justo cuando el pool está en
		// POOL_STATE_UNAVAIL (libzfs_pool.c, zpool_get_prop), o sea
		// exactamente en el caso FAULTED, que es el que más urge alertar.
		// El cero solo impide calcular el porcentaje de capacidad.
		if p.TotalBytes > 0 {
			pct := int(p.UsedBytes * 100 / p.TotalBytes)
			switch {
			case pct >= st.CapCritPct:
				a.RaiseKind(ctx, "crit", "pool."+p.Name, "pools:"+p.Name,
					fmt.Sprintf("Pool %s al %d%% de capacidad (crítico ≥ %d%%)", p.Name, pct, st.CapCritPct),
					"pool_capacity", map[string]any{"pool": p.Name, "pct": pct, "threshold": st.CapCritPct})
			case pct >= st.CapWarnPct:
				a.RaiseKind(ctx, "warn", "pool."+p.Name, "pools:"+p.Name,
					fmt.Sprintf("Pool %s al %d%% de capacidad (aviso ≥ %d%%)", p.Name, pct, st.CapWarnPct),
					"pool_capacity", map[string]any{"pool": p.Name, "pct": pct, "threshold": st.CapWarnPct})
			case pct < st.CapWarnPct-clearMargin:
				a.clearKind(ctx, "pool."+p.Name, "pool_capacity")
			}
		}
		// Cualquier estado que no sea ONLINE alerta, incluidos SUSPENDED,
		// UNAVAIL y REMOVED, que antes no tenían rama (model.StatusLevel).
		if lvl := model.StatusLevel(p.Status); lvl != "" {
			a.RaiseKind(ctx, lvl, "pool."+p.Name, "pools:"+p.Name, "Pool "+p.Name+" "+p.Status,
				"pool_status", map[string]any{"pool": p.Name, "status": p.Status})
		} else {
			a.clearKind(ctx, "pool."+p.Name, "pool_status")
		}
		if p.Status == "ONLINE" {
			a.clearVdevStates(ctx, p.Name)
		}
		// Errores NUEVOS por dispositivo (#254). ZFS solo degrada un disco
		// cuando los contadores superan su umbral interno, así que por debajo
		// de eso sigue ONLINE sumando errores, y esa banda es justo el aviso
		// temprano: un cable que se va, una controladora que pierde
		// escrituras, un disco que empieza a devolver basura que la
		// redundancia aún repara. Se alerta del crecimiento, no del
		// acumulado, que arrastra incidentes ya resueltos.
		for _, v := range p.Vdevs {
			if v.ReadRecent+v.WriteRecent+v.CksumRecent == 0 {
				continue
			}
			a.RaiseKind(ctx, "warn", "vdeverr."+p.Name+"."+v.Dev, "pools:"+p.Name,
				fmt.Sprintf("Errores nuevos en %s del pool %s (lectura +%d, escritura +%d, checksum +%d)",
					v.Dev, p.Name, v.ReadRecent, v.WriteRecent, v.CksumRecent),
				"vdev_errors", map[string]any{
					"pool": p.Name, "dev": v.Dev,
					"read": v.ReadRecent, "write": v.WriteRecent, "cksum": v.CksumRecent,
				})
		}
		// kind "trim" no aplica: sus "errores" no son errores de datos.
		if st.NotifyScrubErrors && p.Scrub.State == "done" && p.Scrub.Errors > 0 && p.Scrub.Kind != "trim" {
			a.RaiseKind(ctx, "warn", "scrub."+p.Name, "pools:"+p.Name,
				fmt.Sprintf("Scrub de %s terminó con %d errores", p.Name, p.Scrub.Errors),
				"scrub_errors", map[string]any{"pool": p.Name, "errors": p.Scrub.Errors})
		}
	}
	a.trackPools(ctx, pools)
}

// trackPools persiste los pools vistos en known_pools y alerta (crit,
// kind pool_missing) de los conocidos que llevan más de poolMissingAfter
// sin aparecer en zpool list (#136). Distingue "nunca visto" (instalación
// fresca: tabla vacía, sin alertas) de "visto antes y ahora ausente".
// Solo lectura: nunca se intenta importar.
func (a *Alerter) trackPools(ctx context.Context, pools []model.Pool) {
	now := time.Now().UTC()
	if a.poolMissingAfter <= 0 {
		a.poolMissingAfter = 5 * time.Minute
	}
	seen := make(map[string]bool, len(pools))
	for _, p := range pools {
		seen[p.Name] = true
		if _, err := a.db.ExecContext(ctx,
			`INSERT INTO known_pools(name, first_seen_at, last_seen_at) VALUES(?,?,?)
			 ON CONFLICT(name) DO UPDATE SET last_seen_at=excluded.last_seen_at`,
			p.Name, now.Format(time.RFC3339), now.Format(time.RFC3339)); err != nil {
			log.Printf("alerts: known_pools upsert %s: %v", p.Name, err)
		}
		// Ha vuelto: si desaparece otra vez, es un episodio nuevo (#398).
		a.clearKind(ctx, "pool."+p.Name, "pool_missing")
	}
	a.presentMu.Lock()
	a.present = seen
	a.presentMu.Unlock()
	cutoff := now.Add(-a.poolMissingAfter).Format(time.RFC3339)
	rows, err := a.db.QueryContext(ctx,
		"SELECT name, last_seen_at FROM known_pools WHERE last_seen_at < ?", cutoff)
	if err != nil {
		log.Printf("alerts: known_pools listar: %v", err)
		return
	}
	defer rows.Close()
	type missing struct {
		name     string
		lastSeen time.Time
	}
	var missingPools []missing
	for rows.Next() {
		var m missing
		var last string
		if err := rows.Scan(&m.name, &last); err != nil {
			log.Printf("alerts: known_pools scan: %v", err)
			return
		}
		if seen[m.name] {
			continue // ya reapareció: last_seen está fresco, no debería pasar
		}
		m.lastSeen = parseTS(last)
		missingPools = append(missingPools, m)
	}
	if err := rows.Err(); err != nil {
		log.Printf("alerts: known_pools: %v", err)
		return
	}
	if len(missingPools) == 0 {
		return
	}
	importable, checked := a.importableSet(ctx)
	for _, m := range missingPools {
		mins := int(now.Sub(m.lastSeen).Minutes())
		message := fmt.Sprintf("Pool %s no importado (no aparece en zpool list; visto por última vez hace %d min)",
			m.name, mins)
		if checked && !importable[m.name] {
			message = fmt.Sprintf("Pool %s no encontrado: no está importado y zpool import no lo ve "+
				"(discos no disponibles o pool eliminado; visto por última vez hace %d min)", m.name, mins)
		}
		a.RaiseKind(ctx, "crit", "pool."+m.name, "pools:"+m.name, message,
			"pool_missing", map[string]any{"pool": m.name, "mins": mins})
	}
}

// MissingPools devuelve los pools conocidos que no aparecen en zpool list
// desde hace más de poolMissingAfter (#136). Contrato de GET /api/pools/missing.
func (a *Alerter) MissingPools(ctx context.Context) ([]model.MissingPool, error) {
	if a.poolMissingAfter <= 0 {
		a.poolMissingAfter = 5 * time.Minute
	}
	cutoff := time.Now().UTC().Add(-a.poolMissingAfter).Format(time.RFC3339)
	rows, err := a.db.QueryContext(ctx,
		"SELECT name, last_seen_at FROM known_pools WHERE last_seen_at < ? ORDER BY name", cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	a.presentMu.RLock()
	present := a.present
	a.presentMu.RUnlock()
	out := []model.MissingPool{}
	for rows.Next() {
		var m model.MissingPool
		var last string
		if err := rows.Scan(&m.Name, &last); err != nil {
			return nil, err
		}
		if present[m.Name] {
			continue
		}
		m.LastSeen = parseTS(last)
		m.Importable = true
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		if importable, checked := a.importableSet(ctx); checked {
			for i := range out {
				out[i].Importable = importable[out[i].Name]
			}
		}
	}
	return out, nil
}

// EvaluateDisks aplica umbrales de temperatura y estado SMART.
func (a *Alerter) EvaluateDisks(ctx context.Context, disks []model.Disk) {
	st, err := a.st.Load(ctx)
	if err != nil {
		st = settings.Defaults()
	}
	for _, d := range disks {
		if d.TempC != nil {
			warn, crit := st.TempThresholds(d.Kind)
			level, limit := "", 0
			switch t := int(*d.TempC); {
			case t >= crit:
				level, limit = "crit", crit
			case t >= warn:
				level, limit = "warn", warn
			case t < warn-clearMargin:
				a.clearKind(ctx, "disk."+d.Dev, "disk_temp")
			}
			if level != "" {
				a.RaiseKind(ctx, level, "disk."+d.Dev, "disks:"+d.Dev,
					fmt.Sprintf("Disco %s a %.0f °C (umbral %d °C)", d.Dev, *d.TempC, limit),
					"disk_temp", map[string]any{"dev": d.Dev, "temp": int(*d.TempC), "threshold": limit, "disk_kind": d.Kind})
			}
		}
		if !st.NotifySmartChange {
			continue
		}
		switch d.Smart {
		case "crit":
			a.RaiseKind(ctx, "crit", "smart."+d.Dev, "disks:"+d.Dev,
				fmt.Sprintf("SMART crítico en %s: %s", d.Dev, d.SmartDetail),
				"smart_status", map[string]any{"dev": d.Dev, "detail": d.SmartDetail})
		case "warn":
			a.RaiseKind(ctx, "warn", "smart."+d.Dev, "disks:"+d.Dev,
				fmt.Sprintf("SMART con avisos en %s: %s", d.Dev, d.SmartDetail),
				"smart_status", map[string]any{"dev": d.Dev, "detail": d.SmartDetail})
		case "ok":
			a.clearKind(ctx, "smart."+d.Dev, "smart_status")
		}
	}
}

// List devuelve las últimas alertas (limit), más recientes primero.
func (a *Alerter) List(ctx context.Context, limit int) ([]model.Alert, error) {
	// Las NO reconocidas primero, y solo después por recencia.
	//
	// Ordenar solo por id dejaba fuera del LIMIT a una alerta activa en cuanto
	// hubiera suficientes posteriores, y todos los consumidores filtran por
	// "activa" DESPUÉS del corte: el panel, la campana y el tool MCP decían a
	// la vez que no pasaba nada con un pool DEGRADED (#246). El id no sirve de
	// proxy de actualidad porque refrescar una alerta activa (mismo
	// source+kind) actualiza ts pero conserva el id del día que empezó.
	rows, err := a.db.QueryContext(ctx,
		"SELECT id, ts, level, source, target, message, acked_at IS NOT NULL FROM alerts "+
			"ORDER BY (acked_at IS NULL) DESC, id DESC LIMIT ?",
		limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Alert{}
	for rows.Next() {
		var al model.Alert
		var ts string
		if err := rows.Scan(&al.ID, &ts, &al.Level, &al.Source, &al.Target, &al.Message, &al.Acked); err != nil {
			return nil, err
		}
		al.Ts = parseTS(ts)
		out = append(out, al)
	}
	return out, rows.Err()
}

// Counts devuelve cuántas alertas hay en total y cuántas sin reconocer.
//
// Es lo que necesita cualquier contador: derivarlo de List(limit) daba
// "total: 100" con 121 filas en la tabla, y un recuento de no reconocidas
// topado por el mismo límite. Una sola consulta, sin traer filas.
func (a *Alerter) Counts(ctx context.Context) (total, unacked int, err error) {
	err = a.db.QueryRowContext(ctx,
		"SELECT count(*), count(*) FILTER (WHERE acked_at IS NULL) FROM alerts").
		Scan(&total, &unacked)
	return total, unacked, err
}

// Ack marca una alerta como reconocida.
func (a *Alerter) Ack(ctx context.Context, id int64) error {
	_, err := a.db.ExecContext(ctx,
		"UPDATE alerts SET acked_at=? WHERE id=? AND acked_at IS NULL",
		time.Now().UTC().Format(time.RFC3339), id)
	return err
}

// parseTS tolera RFC3339 (desde Go) y 'YYYY-MM-DD HH:MM:SS' (defaults SQLite).
func parseTS(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
