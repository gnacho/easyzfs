// Package db — apertura SQLite (modernc.org/sqlite), migraciones embebidas y purgas.
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"strconv"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaV1 string

// migrations — SQL por versión, en orden. Aditivas siempre.
var migrations = []string{
	schemaV1,
	// v2: alertas con objetivo navegable (la UI enlaza a la vista afectada).
	`ALTER TABLE alerts ADD COLUMN target TEXT NOT NULL DEFAULT '';`,
	// v3: suscripciones Web Push (una fila por dispositivo/navegador; el
	// endpoint es una capability URL = secreto, UNIQUE para upsert).
	// users tiene PK TEXT (user), de ahí el tipo de user_id.
	`CREATE TABLE IF NOT EXISTS push_subscriptions (
	  id         INTEGER PRIMARY KEY AUTOINCREMENT,
	  user_id    TEXT NOT NULL REFERENCES users(user) ON DELETE CASCADE,
	  endpoint   TEXT NOT NULL UNIQUE,
	  p256dh     TEXT NOT NULL,
	  auth       TEXT NOT NULL,
	  lang       TEXT NOT NULL DEFAULT 'es',
	  user_agent TEXT,
	  created_at TEXT NOT NULL DEFAULT (datetime('now')),
	  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	);`,
	// v4: índice por usuario para los envíos y el borrado en cascada.
	`CREATE INDEX IF NOT EXISTS idx_push_subscriptions_user ON push_subscriptions(user_id);`,
	// v5: alertas con metadatos estructurados (JSON {"kind":"...","params":{...}})
	// para el catálogo i18n del sender push; message sigue en español (compat UI).
	`ALTER TABLE alerts ADD COLUMN meta TEXT NOT NULL DEFAULT '';`,
	// v6: origin del navegador al suscribirse (window.location.origin). El
	// sender compone notification.navigate/url absolutas con él (Declarative
	// Web Push las exige); vacío = fallback a relativa.
	`ALTER TABLE push_subscriptions ADD COLUMN origin TEXT NOT NULL DEFAULT '';`,
	// v7: preferencias de notificación por usuario y tipo de alerta.
	// Sin fila para (user_id, tipo) = habilitado (default true).
	`CREATE TABLE IF NOT EXISTS notification_preferences (
	  user_id    TEXT NOT NULL REFERENCES users(user) ON DELETE CASCADE,
	  tipo       TEXT NOT NULL,
	  enabled    INTEGER NOT NULL DEFAULT 1,
	  created_at TEXT NOT NULL DEFAULT (datetime('now')),
	  updated_at TEXT NOT NULL DEFAULT (datetime('now')),
	  PRIMARY KEY (user_id, tipo)
	);`,
	// v8: quiet hours (horario silencioso) por usuario. NULL en quiet_start/
	// quiet_end = desactivado; la ventana es hora local en tz y puede cruzar
	// medianoche. Las críticas la atraviesan siempre.
	`CREATE TABLE IF NOT EXISTS notification_quiet_hours (
	  user_id     TEXT PRIMARY KEY REFERENCES users(user) ON DELETE CASCADE,
	  quiet_start INTEGER,
	  quiet_end   INTEGER,
	  tz          TEXT NOT NULL DEFAULT 'Europe/Madrid',
	  updated_at  TEXT NOT NULL DEFAULT (datetime('now'))
	);`,
	// v9: cola de entrega diferida: las alertas no críticas encoladas durante
	// quiet hours; el ticker del sender las envía al terminar la ventana.
	`CREATE TABLE IF NOT EXISTS notification_queue (
	  id         INTEGER PRIMARY KEY AUTOINCREMENT,
	  user_id    TEXT NOT NULL REFERENCES users(user) ON DELETE CASCADE,
	  tipo       TEXT NOT NULL,
	  severity   TEXT NOT NULL DEFAULT 'normal',
	  datos_json TEXT NOT NULL DEFAULT '{}',
	  created_at TEXT NOT NULL DEFAULT (datetime('now'))
	);`,
	// v10: índice para el vaciado de la cola por usuario.
	`CREATE INDEX IF NOT EXISTS idx_notification_queue_user ON notification_queue(user_id, tipo);`,
	// v11: idioma por usuario (skill webapp-shell: users.language = fuente de
	// verdad; localStorage del navegador solo es caché). 'auto' = navegador.
	`ALTER TABLE users ADD COLUMN language TEXT NOT NULL DEFAULT 'auto';`,
	// v12: replicación ZFS (send/recv local y SSH, lote C). Incremental con
	// bookmark 'ezrepl-last' (last_bookmark = snapshot al que apunta); raw=1
	// fuerza 'zfs send -w' (obligatorio en datasets cifrados); force_full=1
	// permite reiniciar la replicación destruyendo el destino si el
	// incremental diverge. schedule usa el formato de jobs (daily@06:00…).
	`CREATE TABLE IF NOT EXISTS replication_jobs (
	  id            INTEGER PRIMARY KEY,
	  source        TEXT NOT NULL,
	  dest_type     TEXT NOT NULL CHECK(dest_type IN ('local','ssh')),
	  dest_dataset  TEXT NOT NULL,
	  host          TEXT NOT NULL DEFAULT '',
	  user          TEXT NOT NULL DEFAULT '',
	  port          INTEGER NOT NULL DEFAULT 22,
	  raw           INTEGER NOT NULL DEFAULT 0,
	  force_full    INTEGER NOT NULL DEFAULT 0,
	  schedule      TEXT NOT NULL,
	  enabled       INTEGER NOT NULL DEFAULT 1,
	  last_bookmark TEXT NOT NULL DEFAULT '',
	  last_run      TEXT,
	  last_ok       INTEGER,
	  last_error    TEXT NOT NULL DEFAULT '',
	  created_at    TEXT NOT NULL DEFAULT (datetime('now'))
	);`,
	// v13: nombre visible del usuario (saludos en la app; el login sigue
	// siendo 'user'). Vacío = mostrar el username.
	`ALTER TABLE users ADD COLUMN display_name TEXT NOT NULL DEFAULT '';`,
	// v14: email opcional del usuario (perfil; no se usa para envíos).
	`ALTER TABLE users ADD COLUMN email TEXT NOT NULL DEFAULT '';`,
	// v15: columna kind en alerts para deduplicar por (source, kind) y no por
	// mensaje exacto — los contadores volátiles (p. ej. CRC que crece cada
	// pasada) generaban una alerta+push nueva cada 10 min (bug 3-Ago-2026).
	`ALTER TABLE alerts ADD COLUMN kind TEXT NOT NULL DEFAULT '';`,
	// v16: avatar del usuario (foto de perfil). Nombre del fichero dentro de
	// <datadir>/avatars/ (p. ej. 'nacho.webp'); vacío = sin foto.
	`ALTER TABLE users ADD COLUMN avatar TEXT NOT NULL DEFAULT '';`,
	// v17: DLQ del webhook saliente (issue #18): eventos no entregados tras
	// agotar reintentos. event_id = id de la alerta (clave de idempotencia).
	`CREATE TABLE IF NOT EXISTS webhook_events (
	  event_id  TEXT PRIMARY KEY,
	  payload   TEXT NOT NULL,
	  sent_at   TEXT NOT NULL DEFAULT (datetime('now')),
	  error     TEXT NOT NULL
	);`,
	// v18: historial de actualizaciones (#28). Registra cada apply con
	// versión origen/destino, quién y estado.
	`CREATE TABLE IF NOT EXISTS update_history (
	  event_id     TEXT PRIMARY KEY,
	  timestamp    TEXT NOT NULL DEFAULT (datetime('now')),
	  action       TEXT NOT NULL DEFAULT 'update',
	  channel      TEXT NOT NULL DEFAULT 'stable',
	  version_from TEXT NOT NULL,
	  version_to   TEXT NOT NULL,
	  initiated_by TEXT,
	  status       TEXT NOT NULL DEFAULT 'started',
	  duration_ms  INTEGER,
	  notes        TEXT
	);
	CREATE INDEX IF NOT EXISTS idx_update_hist_ts ON update_history(timestamp);`,
	// v19: TOTP 2FA (#84). totp_secret es base32 del servidor (inicialmente el
	// secreto provisional al hacer setup, promovido a activo al confirmar);
	// totp_enabled=1 tras confirmar el primer código. Los recovery codes se
	// guardan hasheados (RecoveryHash), nunca en claro.
	`ALTER TABLE users ADD COLUMN totp_secret TEXT NOT NULL DEFAULT '';
	ALTER TABLE users ADD COLUMN totp_enabled INTEGER NOT NULL DEFAULT 0;
	CREATE TABLE IF NOT EXISTS totp_recovery (
	  user       TEXT NOT NULL REFERENCES users(user) ON DELETE CASCADE,
	  code_hash  TEXT NOT NULL,
	  used       INTEGER NOT NULL DEFAULT 0,
	  created_at TEXT NOT NULL DEFAULT (datetime('now')),
	  PRIMARY KEY (user, code_hash)
	);`,
	// v20: tendencia de capacidad larga (#85). series_daily agrega por día
	// (AVG/MIN/MAX) las muestras crudas que van a purgarse, permitiendo rangos
	// de hasta 5 años sin guardar todo el detalle. El mantenimiento rellena
	// esta tabla ANTES de borrar las crudas; Range() la usa para from < hoy-30d.
	`CREATE TABLE IF NOT EXISTS series_daily (
	  source TEXT NOT NULL,
	  day    TEXT NOT NULL,
	  avg    REAL NOT NULL,
	  min    REAL NOT NULL,
	  max    REAL NOT NULL,
	  count  INTEGER NOT NULL,
	  PRIMARY KEY (source, day)
	);
	CREATE INDEX IF NOT EXISTS idx_series_daily_source_day ON series_daily(source, day);`,
	// v21: API keys de solo lectura (#87). key_hash es SHA-256 hex; la clave
	// en claro (ez_...) se muestra UNA vez al crearla y nunca se guarda.
	`CREATE TABLE IF NOT EXISTS api_keys (
	  id         INTEGER PRIMARY KEY AUTOINCREMENT,
	  name       TEXT NOT NULL,
	  key_hash   TEXT NOT NULL UNIQUE,
	  created_at TEXT NOT NULL DEFAULT (datetime('now')),
	  last_used  TEXT
	);`,
	// v22: canales de alerta editables desde Ajustes (#134). Una fila única
	// con la config completa (incluidos secretos, que nunca salen por la API).
	`CREATE TABLE IF NOT EXISTS channel_configs (
	  name       TEXT PRIMARY KEY,
	  json       TEXT NOT NULL,
	  updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	);`,
	// v23: pools conocidos (#136). Se persiste qué pools ha visto el colector
	// y cuándo, para alertar cuando un pool conocido deja de importarse
	// (p. ej. fallo de auto-import tras un corte de luz). Solo lectura: la app
	// nunca importa por su cuenta.
	`CREATE TABLE IF NOT EXISTS known_pools (
	  name         TEXT PRIMARY KEY,
	  first_seen_at TEXT NOT NULL,
	  last_seen_at  TEXT NOT NULL
	);`,
	// v24: anti-replay de TOTP (RFC 6238 §5.2: un código no debe aceptarse dos
	// veces). totp_last_step guarda el time-step del último código aceptado;
	// la validación solo acepta steps estrictamente posteriores y el avance se
	// hace con un UPDATE condicionado (atómico frente a peticiones paralelas).
	`ALTER TABLE users ADD COLUMN totp_last_step INTEGER NOT NULL DEFAULT 0;`,
	// v25: fin de episodio de una alerta (#398). La fila activa se marca
	// cuando su condición desaparece (pool ONLINE, temperatura bajo el
	// umbral...). Si vuelve con la fila aún sin reconocer, es un episodio
	// nuevo y se notifica; antes se refrescaba en silencio.
	`ALTER TABLE alerts ADD COLUMN cleared_at TEXT;`,
	// v26: retención de los snapshots ezrepl-* en el DESTINO de cada job de
	// replicación (#474). Antes nadie los borraba y se acumulaban sin límite.
	`ALTER TABLE replication_jobs ADD COLUMN retention TEXT NOT NULL DEFAULT '1m';`,
	// v27: el botón "Entrar en modo demo" del login deja de tener interruptor
	// en Ajustes y pasa a desactivado por defecto (#514). Save guarda la
	// estructura entera, así que las bases existentes tienen un true escrito
	// aunque nadie lo eligiera: se apaga una vez. Se puede volver a encender
	// con PUT /api/settings. En una base nueva no hay fila y no hace nada.
	`UPDATE settings SET json = json_set(json, '$.demo_enabled', json('false')) WHERE id = 1;`,
	// v28: reconocer una alerta la silencia hasta que su condición se
	// despeje (#368), y eso se mira en las filas reconocidas sin cleared_at.
	// Antes clearKind no tocaba las reconocidas, así que todas las antiguas
	// están sin despejar: se dan por despejadas para que un ack viejo no
	// silencie nada.
	`UPDATE alerts SET cleared_at = COALESCE(acked_at, datetime('now')) WHERE acked_at IS NOT NULL AND cleared_at IS NULL;`,
	// v29: los ids de job no se reutilizan nunca. Los snapshots llevan el id de
	// su job en el nombre ("-j<id>") y cada job poda los suyos: sin
	// AUTOINCREMENT, SQLite daba el id del último job borrado al siguiente, y
	// este aplicaba su retención a los snapshots del anterior. SQLite no deja
	// añadir AUTOINCREMENT a una tabla existente, así que se rehacen las dos
	// conservando ids y datos (nada las referencia con REFERENCES). El contador
	// parte del mayor id visto también en historial, auditoría y alertas, para
	// no repetir el de un job borrado antes de esta versión.
	`ALTER TABLE jobs RENAME TO jobs_v28;
	CREATE TABLE jobs (
	  id          INTEGER PRIMARY KEY AUTOINCREMENT,
	  tipo        TEXT NOT NULL,
	  target      TEXT NOT NULL,
	  schedule    TEXT NOT NULL,
	  retention   TEXT,
	  enabled     INTEGER NOT NULL DEFAULT 1,
	  last_run    TEXT,
	  last_result TEXT,
	  created_at  TEXT NOT NULL DEFAULT (datetime('now'))
	);
	INSERT INTO jobs(id, tipo, target, schedule, retention, enabled, last_run, last_result, created_at)
	  SELECT id, tipo, target, schedule, retention, enabled, last_run, last_result, created_at FROM jobs_v28;
	DROP TABLE jobs_v28;
	DELETE FROM sqlite_sequence WHERE name = 'jobs';
	INSERT INTO sqlite_sequence(name, seq) SELECT 'jobs', COALESCE(MAX(id), 0) FROM (
	  SELECT id FROM jobs
	  UNION ALL SELECT job_id FROM job_history WHERE tipo != 'replication'
	  UNION ALL SELECT CAST(json_extract(CASE WHEN json_valid(detail) THEN detail END, '$.id') AS INTEGER)
	    FROM audit_log WHERE action IN ('job.create', 'job.delete')
	  UNION ALL SELECT CAST(target AS INTEGER) FROM audit_log WHERE action = 'job.patch'
	  UNION ALL SELECT CAST(substr(source, 5) AS INTEGER) FROM alerts WHERE source LIKE 'job:%'
	);
	ALTER TABLE replication_jobs RENAME TO replication_jobs_v28;
	CREATE TABLE replication_jobs (
	  id            INTEGER PRIMARY KEY AUTOINCREMENT,
	  source        TEXT NOT NULL,
	  dest_type     TEXT NOT NULL CHECK(dest_type IN ('local','ssh')),
	  dest_dataset  TEXT NOT NULL,
	  host          TEXT NOT NULL DEFAULT '',
	  user          TEXT NOT NULL DEFAULT '',
	  port          INTEGER NOT NULL DEFAULT 22,
	  raw           INTEGER NOT NULL DEFAULT 0,
	  force_full    INTEGER NOT NULL DEFAULT 0,
	  schedule      TEXT NOT NULL,
	  enabled       INTEGER NOT NULL DEFAULT 1,
	  last_bookmark TEXT NOT NULL DEFAULT '',
	  last_run      TEXT,
	  last_ok       INTEGER,
	  last_error    TEXT NOT NULL DEFAULT '',
	  created_at    TEXT NOT NULL DEFAULT (datetime('now')),
	  retention     TEXT NOT NULL DEFAULT '1m'
	);
	INSERT INTO replication_jobs(id, source, dest_type, dest_dataset, host, user, port, raw, force_full,
	    schedule, enabled, last_bookmark, last_run, last_ok, last_error, created_at, retention)
	  SELECT id, source, dest_type, dest_dataset, host, user, port, raw, force_full,
	    schedule, enabled, last_bookmark, last_run, last_ok, last_error, created_at, retention
	  FROM replication_jobs_v28;
	DROP TABLE replication_jobs_v28;
	DELETE FROM sqlite_sequence WHERE name = 'replication_jobs';
	INSERT INTO sqlite_sequence(name, seq) SELECT 'replication_jobs', COALESCE(MAX(id), 0) FROM (
	  SELECT id FROM replication_jobs
	  UNION ALL SELECT job_id FROM job_history WHERE tipo = 'replication'
	  UNION ALL SELECT CAST(json_extract(CASE WHEN json_valid(detail) THEN detail END, '$.id') AS INTEGER)
	    FROM audit_log WHERE action IN ('replication.create', 'replication.delete')
	  UNION ALL SELECT CAST(target AS INTEGER) FROM audit_log WHERE action = 'replication.patch'
	  UNION ALL SELECT CAST(substr(source, 6) AS INTEGER) FROM alerts WHERE source LIKE 'repl:%'
	);`,
}

// Open abre la BD con WAL, busy_timeout y una sola conexión escritora.
func Open(path string) (*sql.DB, error) {
	dsn := "file:" + path +
		"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_pragma=synchronous(NORMAL)&_pragma=cache_size(-8192)"
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1) // escrituras serializadas; lecturas rápidas en WAL
	if err := d.Ping(); err != nil {
		d.Close()
		return nil, fmt.Errorf("ping sqlite: %w", err)
	}
	return d, nil
}

// schemaVersion — hasta dónde está migrada la base.
//
// Antes, cualquier fallo al leer esto se tomaba por "base recién creada" y se
// reaplicaban todas las migraciones desde la primera. Para una base nueva está
// bien, pero una base BLOQUEADA, CORRUPTA o a la que le falta la tabla de
// versiones tomaba el mismo camino y moría en la migración 2 con "duplicate
// column name: target" (medido), que manda a mirar el esquema en vez de la
// restauración, el bloqueo o la corrupción que lo causó (#308).
//
// Para no tener que adivinar leyendo el texto de un error, se le pregunta al
// esquema: sqlite_master existe siempre, así que si ESA consulta falla es un
// problema de verdad y se devuelve.
func schemaVersion(ctx context.Context, d *sql.DB) (int, error) {
	var tablas, conVersiones int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(*) FILTER (WHERE name='migrations')
		FROM sqlite_master WHERE type='table'`).Scan(&tablas, &conVersiones); err != nil {
		return 0, fmt.Errorf("leer el esquema de la base: %w", err)
	}
	if conVersiones == 0 {
		if tablas > 0 {
			// Reconstruir la versión adivinando qué migraciones corrieron
			// sería peor: podría marcar como completo un esquema a medias.
			return 0, fmt.Errorf("la base tiene %d tablas pero le falta la tabla 'migrations', "+
				"así que no se sabe por qué versión va: restaura una copia de seguridad "+
				"o parte de una base vacía (los datos no se tocan)", tablas)
		}
		return 0, nil // base nueva: la tabla la crea la primera migración
	}
	var version int
	if err := d.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(version),0) FROM migrations").Scan(&version); err != nil {
		return 0, fmt.Errorf("leer la versión del esquema: %w", err)
	}
	return version, nil
}

// CheckImportable — ¿arrancaría EasyZFS con esta base? Lo usa la importación
// de copias de seguridad ANTES de instalarla (#384). Solo comprobaba que fuera
// SQLite sano: el .db de otra aplicación pasaba, se instalaba y el arranque
// moría en Migrate (log.Fatalf, servicio caído y arreglo por SSH). Exige lo
// mismo que el arranque: tabla de versiones con una versión que este binario
// conozca, y usuarios.
func CheckImportable(ctx context.Context, path string) error {
	d, err := sql.Open("sqlite", "file:"+path+"?_pragma=query_only(1)")
	if err != nil {
		return err
	}
	defer d.Close()
	version, err := schemaVersion(ctx, d)
	if err != nil {
		return fmt.Errorf("no es una copia de seguridad de EasyZFS: %w", err)
	}
	if version == 0 {
		return fmt.Errorf("no es una copia de seguridad de EasyZFS: la base está vacía")
	}
	if version > len(migrations) {
		return fmt.Errorf("copia de una versión más nueva de EasyZFS (esquema v%d, esta versión llega a v%d): "+
			"actualiza EasyZFS antes de importarla", version, len(migrations))
	}
	var users int
	if err := d.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='users'`).Scan(&users); err != nil {
		return err
	}
	if users == 0 {
		return fmt.Errorf("no es una copia de seguridad de EasyZFS: no tiene tabla de usuarios")
	}
	return nil
}

// Migrate aplica las migraciones pendientes en orden (cada una en su tx).
func Migrate(ctx context.Context, d *sql.DB) error {
	version, err := schemaVersion(ctx, d)
	if err != nil {
		return err
	}
	for i, m := range migrations {
		v := i + 1
		if v <= version {
			continue
		}
		tx, err := d.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, m); err != nil {
			tx.Rollback()
			return fmt.Errorf("migración %d: %w", v, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO migrations(version) VALUES (?)", v); err != nil {
			tx.Rollback()
			return fmt.Errorf("migración %d (registro): %w", v, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("migración %d (commit): %w", v, err)
		}
	}
	return nil
}

// SizeBytes devuelve el tamaño total de la BD (main + WAL + SHM) para /api/version.
func SizeBytes(path string) int64 {
	var total int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}

// Las columnas de tiempo (series.ts, alerts.ts, job_history.ts,
// sessions.expires_at…) se guardan en RFC3339 ("2006-01-02T15:04:05Z"), así que
// los límites de las comparaciones deben generarse en ESE formato. Con
// datetime(), que devuelve "2006-01-02 15:04:05", el byte 11 ('T' 0x54 frente a
// ' ' 0x20) decide cualquier comparación entre dos instantes del MISMO día
// natural, y la ventana se desplaza un día entero (#217). strftime deja el
// índice (source, ts) utilizable, a diferencia de convertir la columna fila a
// fila. Cuidado con el DEFAULT (datetime('now')) de series.ts: solo saldría si
// alguien insertara sin ts, y generaría el formato equivocado; todos los
// insertores pasan el valor explícito en RFC3339 desde el commit inicial.
const (
	tsFormat = "'%Y-%m-%dT%H:%M:%SZ'"
	tsNow    = "strftime(" + tsFormat + ", 'now')"
	tsCutoff = "strftime(" + tsFormat + ", 'now', '-' || ? || ' days')"
)

// RollupSeriesToDaily agrega a series_daily (AVG/MIN/MAX por source y día)
// todas las muestras crudas más viejas que retentionDays, y luego las borra.
// UPSERT: re-agregar un día ya presente lo recalcula (idempotente).
//
// Agregado + purga van en UNA transacción (#205): si el proceso muere entre
// ambos pasos (corte de luz, OOM-kill) sin el commit, la próxima pasada de
// mantenimiento repite limpio desde el mismo estado consistente — sin esto,
// las crudas seguían sin borrar y la siguiente pasada las volvía a agregar
// sobre el rollup ya hecho, duplicando count/avg/min/max para siempre.
func RollupSeriesToDaily(ctx context.Context, d *sql.DB, retentionDays int) (int64, error) {
	cutoff := "strftime(" + tsFormat + ", 'now', '-' || " + strconv.Itoa(retentionDays) + " || ' days')"
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck // no-op tras Commit
	// 1. Agregar crudas viejas → series_daily (por source y día).
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_daily (source, day, avg, min, max, count)
		SELECT source, substr(ts, 1, 10) AS day,
		       AVG(value), MIN(value), MAX(value), COUNT(*)
		FROM series
		WHERE ts < `+cutoff+`
		GROUP BY source, day
		ON CONFLICT(source, day) DO UPDATE SET
		  avg = (avg * count + excluded.avg * excluded.count) / (count + excluded.count),
		  min = MIN(min, excluded.min),
		  max = MAX(max, excluded.max),
		  count = count + excluded.count`); err != nil {
		return 0, err
	}
	// 2. Borrar las crudas ya agregadas.
	res, err := tx.ExecContext(ctx, "DELETE FROM series WHERE ts < "+cutoff)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

// PurgeSeriesDaily borra agregados diarios más viejos que days (retención
// larga: 5 años por defecto para la tendencia de capacidad).
func PurgeSeriesDaily(ctx context.Context, d *sql.DB, days int) (int64, error) {
	res, err := d.ExecContext(ctx,
		"DELETE FROM series_daily WHERE day < date('now', '-' || ? || ' days')", days)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// PurgeSessions borra sesiones expiradas.
func PurgeSessions(ctx context.Context, d *sql.DB) error {
	_, err := d.ExecContext(ctx, "DELETE FROM sessions WHERE expires_at < "+tsNow)
	return err
}

// PurgeAlerts borra alertas reconocidas más viejas que days días.
func PurgeAlerts(ctx context.Context, d *sql.DB, days int) error {
	_, err := d.ExecContext(ctx,
		"DELETE FROM alerts WHERE acked_at IS NOT NULL AND ts < "+tsCutoff, days)
	return err
}

// PurgeJobHistory borra historial de jobs más viejo que days días.
func PurgeJobHistory(ctx context.Context, d *sql.DB, days int) error {
	_, err := d.ExecContext(ctx,
		"DELETE FROM job_history WHERE ts < "+tsCutoff, days)
	return err
}

// Checkpoint hace wal_checkpoint(TRUNCATE) (mantenimiento semanal).
func Checkpoint(ctx context.Context, d *sql.DB) error {
	_, err := d.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return err
}
