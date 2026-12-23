// Package config — env → struct validada. Fallo aquí = exit 1 con mensaje claro.
package config

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config — configuración de la app (todo por variables de entorno).
type Config struct {
	ListenAddr    string // LISTEN_ADDR (def ":8080")
	DBPath        string // DB_PATH (def "/var/lib/easyzfs/app.db")
	SessionSecret []byte // SESSION_SECRET (sha256 del valor; si falta, efímero + aviso)
	Demo          bool   // DEMO=1 → datos mock + mutaciones 403 demo_mode
	Mock          bool   // MOCK=1 → colectores mock (datos reales mutan y fallarán)
	AdminPassword string // ADMIN_PASSWORD para bootstrap del primer admin
	CookieSecure  bool   // COOKIE_SECURE=1 → atributo Secure (tras proxy TLS)
	RetentionDays int    // RETENTION_DAYS series (def 30)

	VAPIDPublicKey  string // VAPID_PUBLIC_KEY (Web Push; la genera el instalador)
	VAPIDPrivateKey string // VAPID_PRIVATE_KEY (solo servidor; si falta, push desactivado)
	VAPIDSubject    string // VAPID_SUBJECT (def "mailto:easyzfs@localhost"; siempre mailto:)

	WebhookSecret  string        // WEBHOOK_SECRET (firma HMAC del webhook saliente)
	WebhookTimeout time.Duration // WEBHOOK_TIMEOUT en segundos (def 10)
	WebhookRetries int           // WEBHOOK_RETRIES (def 3)

	// Email/SMTP (canal de alertas S5). Vacio = email desactivado.
	SMTPHost       string        // SMTP_HOST
	SMTPPort       int           // SMTP_PORT (def 587)
	SMTPUser       string        // SMTP_USER (vacío = SMTP sin autenticación)
	SMTPPass       string        // SMTP_PASS (solo servidor; nunca en logs ni BD)
	SMTPFrom       string        // SMTP_FROM ("EasyZFS <easyzfs@example.com>")
	SMTPEncryption string        // SMTP_ENCRYPTION: none | starttls | tls (def starttls)
	SMTPTimeout    time.Duration // SMTP_TIMEOUT (def 10s)
	SMTPTestTo     string        // SMTP_TEST_TO: fuerza destino de prueba en todos los envíos

	// Canales de alerta adicionales (#86, #134). Vacio = canal desactivado.
	NtfyURL        string // NTFY_URL (p.ej. https://ntfy.sh/mi-topic)
	NtfyToken      string // NTFY_TOKEN (opcional; vacío = sin auth)
	GotifyURL      string // GOTIFY_URL (p.ej. https://gotify.example.com)
	GotifyToken    string // GOTIFY_TOKEN (app token de Gotify)
	SyslogHost     string // SYSLOG_HOST (p.ej. 127.0.0.1)
	SyslogPort     int    // SYSLOG_PORT (def 514)
	SyslogProto    string // SYSLOG_PROTO: udp | tcp (def udp)
	SyslogFacility int    // SYSLOG_FACILITY (def 1 = user)

	// Telegram (#134): Bot API sendMessage. Requiere AMBOS valores.
	TelegramBotToken string // TELEGRAM_BOT_TOKEN (token del bot de @BotFather)
	TelegramChatID   string // TELEGRAM_CHAT_ID (chat/group id de destino)
	// TelegramThreadID (#210): opcional, solo para supergrupos con temas.
	TelegramThreadID string // TELEGRAM_MESSAGE_THREAD_ID (id del tema)

	// Intervalos del colector principal de ZFS (#124/#126).
	// ZpoolInterval = ritmo con la UI abierta (full collect).
	// ZpoolAlertInterval = heartbeat de salud/alertas con la UI cerrada.
	// ZpoolIdleInterval = full collect con la UI cerrada.
	// SensorsInterval = lectura de temperaturas de /sys/class/hwmon. Se puede
	// subir porque en discos afectados leer la temperatura reinicia el
	// temporizador de spindown y 30 s impide que lleguen a dormirse (#328).
	SensorsInterval    time.Duration // EASYZFS_SENSORS_INTERVAL en segundos (def 30)
	ZpoolInterval      time.Duration // EASYZFS_ZPOOL_INTERVAL en segundos (def 10)
	ZpoolAlertInterval time.Duration // EASYZFS_ZPOOL_ALERT_INTERVAL en segundos (def 60)
	ZpoolIdleInterval  time.Duration // EASYZFS_ZPOOL_IDLE_INTERVAL en segundos (def 300)

	// PoolMissingAfter — un pool conocido que no se ve en zpool list durante
	// este tiempo dispara alerta crítica pool_missing (#136). En segundos.
	PoolMissingAfter time.Duration // EASYZFS_POOL_MISSING_AFTER (def 300)

	// MCP (Model Context Protocol, #146): servidor embebido /mcp para
	// asistentes de IA. Desactivado por defecto; requiere EASYZFS_MCP_ENABLED=1
	// y autentica con API keys de solo lectura existentes (ez_...).
	MCPEnabled    bool // EASYZFS_MCP_ENABLED=1
	MCPRatePerMin int  // EASYZFS_MCP_RATE_PER_MIN (def 60)

	// Modo integrado (plugin ProxMenux, issue #188): la app se sirve bajo una
	// ruta base y confía en la identidad firmada que envía el Monitor, en vez
	// de su propio login. Vacíos = instalación independiente (sin cambios).
	BasePath     string // EASYZFS_BASE_PATH (p.ej. "/plugins/easyzfs"), sin barra final
	PluginSecret []byte // EASYZFS_PLUGIN_SECRET (hex) decodificado; nil = no integrado
}

// Integrated — ¿la app corre en modo integrado bajo ProxMenux Monitor?
// Requiere ruta base Y secreto de firma; con uno solo se trata como
// independiente (se avisa en Load).
func (c *Config) Integrated() bool {
	return c.BasePath != "" && len(c.PluginSecret) > 0
}

// DataDir — directorio de datos del daemon (deriva de DB_PATH): ahí viven la
// BD, los backups y el material SSH de la replicación (ssh/id_ed25519 y
// ssh/known_hosts — nunca el ~/.ssh del sistema).
func (c *Config) DataDir() string {
	return filepath.Dir(c.DBPath)
}

// PushEnabled — Web Push operativo: hacen falta AMBAS claves VAPID.
// Sin ellas el servidor arranca igual (aviso en log) y los endpoints de push
// devuelven 503 push_not_configured (el instalador las autoconfigura).
func (c *Config) PushEnabled() bool {
	return c.VAPIDPublicKey != "" && c.VAPIDPrivateKey != ""
}

// Load lee y valida la configuración. No falla: valores por defecto sensatos + avisos.
func Load() *Config {
	cfg := &Config{
		ListenAddr:    env("LISTEN_ADDR", ":8080"),
		DBPath:        env("DB_PATH", "/var/lib/easyzfs/app.db"),
		Demo:          envBool("DEMO"),
		Mock:          envBool("MOCK"),
		AdminPassword: os.Getenv("ADMIN_PASSWORD"),
		CookieSecure:  envBool("COOKIE_SECURE"),
		// Tope de 5 años: coincide con la retención de series_daily y deja
		// el cálculo de 'cutoff' lejísimos del desbordamiento de Duration.
		RetentionDays: envIntMax("RETENTION_DAYS", 30, 1825),

		VAPIDPublicKey:  os.Getenv("VAPID_PUBLIC_KEY"),
		VAPIDPrivateKey: os.Getenv("VAPID_PRIVATE_KEY"),
		VAPIDSubject:    env("VAPID_SUBJECT", "mailto:easyzfs@localhost"),

		WebhookSecret:  os.Getenv("WEBHOOK_SECRET"),
		WebhookTimeout: time.Duration(envIntMax("WEBHOOK_TIMEOUT", 10, int(maxSegundos))) * time.Second,
		// El backoff es RetryDelay * (1 << attempt): con 20 intentos ya son
		// ~12 días de espera, y pasado 63 el desplazamiento desborda y el
		// backoff se desploma a cero.
		WebhookRetries: envIntMax("WEBHOOK_RETRIES", 3, 20),

		SMTPHost:       os.Getenv("SMTP_HOST"),
		SMTPPort:       envInt("SMTP_PORT", 587),
		SMTPUser:       os.Getenv("SMTP_USER"),
		SMTPPass:       os.Getenv("SMTP_PASS"),
		SMTPFrom:       os.Getenv("SMTP_FROM"),
		SMTPEncryption: env("SMTP_ENCRYPTION", "starttls"),
		SMTPTimeout:    time.Duration(envIntMax("SMTP_TIMEOUT", 10, int(maxSegundos))) * time.Second,
		SMTPTestTo:     os.Getenv("SMTP_TEST_TO"),

		NtfyURL:        os.Getenv("NTFY_URL"),
		NtfyToken:      os.Getenv("NTFY_TOKEN"),
		GotifyURL:      os.Getenv("GOTIFY_URL"),
		GotifyToken:    os.Getenv("GOTIFY_TOKEN"),
		SyslogHost:     os.Getenv("SYSLOG_HOST"),
		SyslogPort:     envInt("SYSLOG_PORT", 514),
		SyslogProto:    env("SYSLOG_PROTO", "udp"),
		SyslogFacility: envInt("SYSLOG_FACILITY", 1),

		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID:   os.Getenv("TELEGRAM_CHAT_ID"),
		TelegramThreadID: strings.TrimSpace(os.Getenv("TELEGRAM_MESSAGE_THREAD_ID")),

		SensorsInterval:    time.Duration(envIntMax("EASYZFS_SENSORS_INTERVAL", 30, int(maxSegundos))) * time.Second,
		ZpoolInterval:      time.Duration(envIntMax("EASYZFS_ZPOOL_INTERVAL", 10, int(maxSegundos))) * time.Second,
		ZpoolAlertInterval: time.Duration(envIntMax("EASYZFS_ZPOOL_ALERT_INTERVAL", 60, int(maxSegundos))) * time.Second,
		ZpoolIdleInterval:  time.Duration(envIntMax("EASYZFS_ZPOOL_IDLE_INTERVAL", 300, int(maxSegundos))) * time.Second,

		PoolMissingAfter: time.Duration(envIntMax("EASYZFS_POOL_MISSING_AFTER", 300, int(maxSegundos))) * time.Second,

		MCPEnabled:    envBool("EASYZFS_MCP_ENABLED"),
		MCPRatePerMin: envInt("EASYZFS_MCP_RATE_PER_MIN", 60),

		BasePath:     normalizeBasePath(os.Getenv("EASYZFS_BASE_PATH")),
		PluginSecret: decodePluginSecret(os.Getenv("EASYZFS_PLUGIN_SECRET")),
	}
	if cfg.Demo {
		cfg.Mock = true // demo implica colectores mock
	}
	// Placeholder detection (30-Ago-2026, leccion Yuvomi)
	placeholderMarkers := []string{"cambia", "changeme", "change-me", "example", "placeholder", "your-secret", "replace_me", "xxx"}
	for _, kv := range []struct{ key, val string }{
		{"ADMIN_PASSWORD", cfg.AdminPassword},
		{"WEBHOOK_SECRET", cfg.WebhookSecret},
		{"SMTP_PASS", cfg.SMTPPass},
	} {
		low := strings.ToLower(kv.val)
		for _, m := range placeholderMarkers {
			if kv.val != "" && strings.Contains(low, m) {
				log.Fatalf("config: %s contiene un valor de ejemplo del .env.example; genera un secreto real", kv.key)
			}
		}
	}

	secret := os.Getenv("SESSION_SECRET")
	if secret == "" {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			log.Fatalf("no se pudo generar SESSION_SECRET efímero: %v", err)
		}
		cfg.SessionSecret = b
		log.Println("aviso: SESSION_SECRET no definido; usando secreto efímero (las sesiones no sobreviven a reinicios)")
	} else {
		sum := sha256.Sum256([]byte(secret))
		cfg.SessionSecret = sum[:]
	}
	// Push es opcional: sin clave privada NO se sale; se desactiva con aviso
	// (deploy/install.sh la autoconfigura con `-generate-vapid`).
	if cfg.VAPIDPrivateKey == "" {
		if cfg.VAPIDPublicKey != "" {
			log.Println("aviso: VAPID_PUBLIC_KEY sin VAPID_PRIVATE_KEY; notificaciones push desactivadas")
		} else {
			log.Println("aviso: claves VAPID no configuradas; notificaciones push desactivadas (deploy/install.sh las genera)")
		}
	}
	// Email es opcional: sin SMTP_HOST no se sale; se desactiva con aviso.
	if cfg.SMTPHost == "" {
		log.Println("aviso: SMTP_HOST no configurado; notificaciones por email desactivadas")
	} else if cfg.SMTPFrom == "" {
		log.Println("aviso: SMTP_FROM no configurado; notificaciones por email desactivadas")
	}
	// Telegram (#134): requiere bot token Y chat id.
	if (cfg.TelegramBotToken == "") != (cfg.TelegramChatID == "") {
		missing := "TELEGRAM_CHAT_ID"
		if cfg.TelegramChatID != "" {
			missing = "TELEGRAM_BOT_TOKEN"
		}
		log.Printf("aviso: %s sin valor; canal de Telegram incompleto y desactivado (faltan ambos: TELEGRAM_BOT_TOKEN y TELEGRAM_CHAT_ID)", missing)
	}
	// Modo integrado a medias (issue #188): hace falta ruta base Y secreto.
	if (cfg.BasePath == "") != (len(cfg.PluginSecret) == 0) {
		log.Println("aviso: EASYZFS_BASE_PATH y EASYZFS_PLUGIN_SECRET deben ir juntos; modo integrado desactivado")
	}
	return cfg
}

// normalizeBasePath devuelve la ruta base con barra inicial y sin barra final.
// "" o "/" se tratan como "sin ruta base" (instalación independiente en la raíz).
func normalizeBasePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	return p
}

// decodePluginSecret convierte el secreto hexadecimal del contrato de ProxMenux
// (64 caracteres -> 32 bytes) en la clave HMAC. Un valor no hexadecimal o vacío
// devuelve nil (modo integrado desactivado, con aviso).
func decodePluginSecret(s string) []byte {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		log.Printf("aviso: EASYZFS_PLUGIN_SECRET no es hexadecimal; modo integrado desactivado")
		return nil
	}
	if len(b) != 32 {
		log.Printf("aviso: EASYZFS_PLUGIN_SECRET tiene %d bytes (se esperan 32); modo integrado desactivado", len(b))
		return nil
	}
	return b
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	v := os.Getenv(key)
	return v == "1" || v == "true" || v == "yes"
}

func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// maxSegundos — tope de toda variable que acabe multiplicada por time.Second.
//
// Un día es más de lo que cualquier intervalo o timeout de esta app necesita, y
// basta para que la multiplicación no se acerque siquiera al desbordamiento del
// int64. El tope no es una política sobre lo que alguien quiera configurar: es
// la frontera a partir de la cual el número deja de significar lo que dice.
//
// MEDIDO: a partir de 9223372037 segundos la duración sale NEGATIVA
// (-2562047h47m16s) y time.NewTicker revienta el proceso con "non-positive
// interval for NewTicker". Como no hay ningún recover en el programa, se lleva
// por delante la API, la UI, las alertas y el resto de colectores; y con
// Restart=on-failure y la variable todavía en el fichero de entorno, systemd
// vuelve a arrancarlo directo al mismo panic, para siempre. Justo por debajo
// del desbordamiento tampoco hay nada que salvar: 9223372036 se acepta y deja
// un intervalo de 2562047 horas, o sea no volver a sondear nunca, en silencio.
const maxSegundos int64 = 86400

// envIntMax — como envInt pero con tope. Para las variables cuyo valor acaba
// dentro de una multiplicación de time.Duration o de un desplazamiento de
// bits, donde un número absurdo no da un número absurdo: desborda el int64 y
// sale uno NEGATIVO, que es mucho peor que grande. Fuera de rango se avisa y
// se usa el valor por defecto, en vez de aceptarlo en silencio.
func envIntMax(key string, def, max int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		log.Printf("aviso: %s=%d fuera de rango (1-%d); se usa %d", key, n, max, def)
		return def
	}
	return n
}
