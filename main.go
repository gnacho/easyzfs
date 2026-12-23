// main.go — entrypoint de EasyZFS.
// Wiring: config → db (migraciones) → settings → usuarios (bootstrap) →
// hub SSE → alerter → colectores → acciones → scheduler → HTTP.
// Graceful shutdown: drenar SSE → srv.Shutdown → cerrar SQLite.
package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"easyzfs/deploy"
	"easyzfs/internal/actions"
	"easyzfs/internal/alerts"
	"easyzfs/internal/apikeys"
	"easyzfs/internal/auth"
	"easyzfs/internal/backup"
	"easyzfs/internal/channels"
	"easyzfs/internal/collectors"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/httpapi"
	"easyzfs/internal/hub"
	"easyzfs/internal/longops"
	"easyzfs/internal/mcp"
	"easyzfs/internal/notifier"
	"easyzfs/internal/push"
	"easyzfs/internal/replication"
	"easyzfs/internal/scheduler"
	"easyzfs/internal/security"
	"easyzfs/internal/settings"
	"easyzfs/internal/updater"
	"easyzfs/internal/users"
	"easyzfs/internal/webhook"
)

// Inyectadas por ldflags (-X main.version=... -X main.build=...).
var (
	version = "dev"
	build   = ""
)

//go:embed dist
var distFS embed.FS

func main() {
	// -generate-vapid: imprime un par de claves VAPID para /etc/easyzfs/env
	// (lo usa deploy/install.sh) y sale 0. No toca BD ni configuración.
	genVapid := flag.Bool("generate-vapid", false, "genera un par de claves VAPID (Web Push) y sale")
	// -version: lo usa deploy/easyzfs-apply.sh como prueba de vida del binario
	// ANTES de instalarlo sobre el que está en marcha. Que termine con 0 prueba
	// de una vez que el fichero no está vacío ni truncado y que la arquitectura
	// es la correcta, cosa que ni el tamaño ni los permisos dicen.
	showVersion := flag.Bool("version", false, "imprime la versión y sale")
	// -helpers y -write-helper: los ficheros privilegiados viajan DENTRO del
	// binario, así que la versión que corre siempre puede decir cuáles le
	// corresponden y escribirlos. Sin esto, el updater reemplazaba el binario y
	// dejaba los helpers como estuvieran el día de la instalación (#290).
	// Los usa deploy/easyzfs-apply.sh después de instalar la versión nueva.
	listHelpers := flag.Bool("helpers", false, "lista los helpers privilegiados empotrados (nombre, modo, ruta, sha256) y sale")
	writeHelper := flag.String("write-helper", "", "vuelca a la salida estándar el helper empotrado con ese nombre y sale")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *listHelpers {
		for _, h := range deploy.Helpers() {
			fmt.Printf("%s %o %s %s\n", h.Name, h.Mode, h.Path, h.SHA256())
		}
		return
	}
	if *writeHelper != "" {
		h, ok := deploy.ByName(*writeHelper)
		if !ok {
			log.Fatalf("write-helper: no hay ningún helper llamado %q", *writeHelper)
		}
		if _, err := os.Stdout.Write(h.Data); err != nil {
			log.Fatalf("write-helper: %v", err)
		}
		return
	}
	if *genVapid {
		priv, pub, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			log.Fatalf("generate-vapid: %v", err)
		}
		fmt.Printf("VAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\n", pub, priv)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("sqlite: %v", err)
	}
	if err := db.Migrate(ctx, database); err != nil {
		log.Fatalf("migraciones: %v", err)
	}

	stStore, err := settings.NewStore(database)
	if err != nil {
		log.Fatalf("settings: %v", err)
	}

	userStore := users.NewStore(database)
	if err := userStore.Bootstrap(ctx, cfg.AdminPassword); err != nil {
		log.Fatalf("bootstrap usuarios: %v", err)
	}

	h := hub.NewHub()
	alerter := alerts.New(database, h, stStore)
	alerter.SetPoolMissingAfter(cfg.PoolMissingAfter)

	// Webhook saliente (issue #18): worker async con cola acotada + DLQ. La URL
	// se resuelve de settings en cada envío (dinámica, editable por UI); secret,
	// timeout y retries vienen de env leídos una vez al arranque (bootstrap).
	webhookNotifier := webhook.NewNotifier(webhook.Config{
		Secret:     cfg.WebhookSecret,
		Timeout:    cfg.WebhookTimeout,
		Retries:    cfg.WebhookRetries,
		RetryDelay: time.Second,
	}, database, func() string {
		st, err := stStore.Load(context.Background())
		if err != nil {
			return ""
		}
		return st.Webhook
	})
	alerter.SetWebhook(webhookNotifier)

	// Sender Web Push: inerte si faltan claves VAPID; en demo nunca envía.
	pushSender := push.New(cfg, database, h)
	alerter.SetPush(pushSender)
	// Ticker de la cola de quiet hours (60 s): entrega diferida al terminar
	// la ventana de silencio. En demo o sin VAPID queda inerte.
	go pushSender.RunQueue(ctx)

	// Canales ntfy/gotify/telegram/syslog/email (#86, #134): la config vive en
	// BD (editable desde Ajustes sin reiniciar); el entorno solo la siembra la
	// primera vez (compatibilidad con la config previa por env).
	channelStore := channels.NewStore(database)
	channelCfg, ok, err := channelStore.Load(ctx)
	if err != nil {
		log.Printf("aviso: no se pudo leer la config de canales: %v", err)
	}
	if !ok {
		channelCfg = channels.Config{
			NtfyURL:          cfg.NtfyURL,
			NtfyToken:        cfg.NtfyToken,
			GotifyURL:        cfg.GotifyURL,
			GotifyToken:      cfg.GotifyToken,
			TelegramBotToken: cfg.TelegramBotToken,
			TelegramChatID:   cfg.TelegramChatID,
			TelegramThreadID: cfg.TelegramThreadID,
			SyslogHost:       cfg.SyslogHost,
			SyslogPort:       cfg.SyslogPort,
			SyslogProto:      cfg.SyslogProto,
			SyslogFacility:   cfg.SyslogFacility,
			SMTPHost:         cfg.SMTPHost,
			SMTPPort:         cfg.SMTPPort,
			SMTPUser:         cfg.SMTPUser,
			SMTPPass:         cfg.SMTPPass,
			SMTPFrom:         cfg.SMTPFrom,
			SMTPEncryption:   cfg.SMTPEncryption,
		}
		if err := channelStore.Save(ctx, channelCfg); err != nil {
			log.Printf("aviso: no se pudo sembrar la config de canales: %v", err)
		}
	}
	channelsClient := channels.New(channelCfg)
	// El alerter SIEMPRE recibe el cliente: al configurar un canal desde la UI
	// entra en vigor sin reiniciar (el cliente decide por config en cada evento).
	alerter.SetChannels(channelsClient)
	log.Printf("canales de alerta: ntfy=%v gotify=%v telegram=%v syslog=%v email=%v",
		channelsClient.Configured("ntfy"), channelsClient.Configured("gotify"),
		channelsClient.Configured("telegram"), channelsClient.Configured("syslog"),
		channelsClient.Configured("email"))

	// Canal email (SMTP): mismo origen de config que los canales; se recrea en
	// caliente al guardar desde Ajustes.
	var emailNotifier *notifier.Mailer
	if m := httpapi.MailerFromConfig(channelCfg); m != nil {
		emailNotifier = m
		alerter.SetEmail(m)
	}

	// Colectores (reales o mock) + providers para los handlers.
	providers, cols := collectors.Build(cfg, database, h, alerter)

	act := actions.NewService(database)
	// Un pool conocido que falta solo se ofrece importar si zpool import lo ve.
	alerter.SetImportable(act.PoolImportList)
	jobStore := scheduler.NewStore(database)
	sched := scheduler.New(jobStore, act, h, providers.Disks.Disks)

	// Replicación ZFS send/recv (lote C): store propio + ejecución vía longops.
	longOps := longops.New(h)
	replRunner := replication.NewRunner(replication.NewStore(database), longOps, h, jobStore, cfg.DataDir(), cfg.Mock)
	// Jobs y replicaciones refrescan la caché de pools antes de avisar de que
	// terminaron, para que la UI, que relee al recibir el aviso, vea su resultado.
	if rf, ok := providers.Pools.(interface{ Refresh(context.Context) }); ok {
		sched.SetRefresher(rf.Refresh)
		replRunner.SetRefresher(rf.Refresh)
	}
	// Un job o una replicación que falla avisa por todos los canales (#472).
	sched.SetAlerter(alerter)
	replRunner.SetAlerter(alerter)
	go replRunner.Run(ctx)

	// Copia de seguridad de la BD: colector por frecuencia horaria + handlers.
	backupStore := backup.New(database, cfg.DBPath, stStore)
	go backupStore.RunLoop(ctx)

	// Updater: detecta releases semver y prepara el apply (el swap lo hace la
	// unit easyzfs-update.path). Inerte si version=dev o sin DATA_DIR escribible.
	updaterSvc := updater.New(version, cfg.DataDir(), os.Getenv("GITHUB_TOKEN"))
	// Chequeo inicial + ticker de 24 h: el estado se cachea y /api/update/status
	// lo lee sin tocar GitHub (evita el rate-limit de la API, patrón NetPulse).
	updaterSvc.Start(ctx)

	// Versión de OpenZFS del host (una vez, al arranque).
	zfsVersion := "mock"
	if !cfg.Mock {
		detCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		zfsVersion = collectors.DetectZFSVersion(detCtx)
		cancel()
	}

	// API keys de solo lectura (#87): el middleware de auth las valida.
	keyStore := apikeys.NewStore(database)
	authManager := auth.NewManager(database, cfg.SessionSecret, cfg.CookieSecure)
	authManager.SetAPIKeys(keyStore)
	if cfg.Integrated() {
		authManager.SetProxMenux(cfg.PluginSecret)
	}

	// MCP para asistentes de IA (#146): opt-in por env, Bearer-only con API keys
	// de solo lectura y tools de solo lectura sobre caches. Se monta fuera del
	// middleware de sesion: nunca acepta cookie.
	var mcpSrv *mcp.Server
	if cfg.MCPEnabled {
		mcpSrv = mcp.New(mcp.Deps{
			Pools: providers.Pools, Disks: providers.Disks,
			Perf: providers.Perf, Caps: providers.Caps,
			Alerter: alerter, Jobs: jobStore,
			Version: version, Build: build, ZFSVersion: zfsVersion, Demo: cfg.Demo,
			RatePerMin: cfg.MCPRatePerMin,
		})
		log.Printf("MCP habilitado en /mcp (rate %d/min)", cfg.MCPRatePerMin)
	}

	srv := httpapi.NewServer(httpapi.Deps{
		Cfg: cfg, DB: database, Auth: authManager,
		Users: userStore, APIKeys: keyStore, Alerter: alerter, Settings: stStore,
		Pools: providers.Pools, Disks: providers.Disks, SysTimers: providers.SysTimers,
		Perf: providers.Perf, Caps: providers.Caps,
		Actions: act, Sched: sched, Jobs: jobStore, Hub: h, Push: pushSender,
		Backup: backupStore, LongOps: longOps, Repl: replRunner, Updater: updaterSvc,
		Channels: channelsClient, ChannelStore: channelStore, Mailer: emailNotifier,
		Version: version, Build: build, ZFSVersion: zfsVersion,
	})

	mux := http.NewServeMux()
	mux.Handle("/api/", srv.Handler())
	if mcpSrv != nil {
		mux.Handle("/mcp", mcpSrv.Handler(keyStore))
	}

	// SPA embebida: estáticos + fallback a index.html.
	webFS, err := fs.Sub(distFS, "dist")
	if err != nil {
		log.Fatalf("embed dist: %v", err)
	}
	mux.Handle("/", spaHandler(http.FS(webFS), indexOverride(cfg, webFS)))

	// Modo integrado (ProxMenux, #188): la app se sirve bajo una ruta base
	// (p.ej. /plugins/easyzfs/). El Monitor manda las peticiones con el prefijo
	// completo; aquí se quita para que el árbol de rutas de arriba las resuelva
	// igual que en una instalación independiente.
	var handler http.Handler = mux
	if base := cfg.BasePath; base != "" {
		root := http.NewServeMux()
		root.Handle(base+"/", http.StripPrefix(base, mux))
		root.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, base+"/", http.StatusMovedPermanently)
		})
		handler = root
	}

	httpSrv := &http.Server{
		Addr: cfg.ListenAddr,
		// Cabeceras de seguridad HTTP en TODAS las respuestas (auditoría P3).
		Handler:           security.Middleware(handler),
		ReadHeaderTimeout: 10 * time.Second,
		// Sin WriteTimeout global: mataría las conexiones SSE.
	}

	// Arranque de colectores y scheduler (goroutines con ctx cancelable).
	for _, c := range cols {
		go c.Run(ctx)
	}
	go sched.Run(ctx)

	go func() {
		log.Printf("EasyZFS %s escuchando en %s (mock=%v demo=%v)", version, cfg.ListenAddr, cfg.Mock, cfg.Demo)
		// Listen y Serve por separado: la prueba de vida para easyzfs-apply.sh
		// (#434) se escribe cuando el puerto ya está abierto, no antes.
		ln, err := net.Listen("tcp", cfg.ListenAddr)
		if err != nil {
			log.Fatalf("http: %v", err)
		}
		updaterSvc.MarkAlive()
		if err := httpSrv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("apagando: drenando conexiones SSE y HTTP…")
	h.Close() // cierra clientes SSE con evento 'bye'
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shCtx); err != nil {
		log.Printf("shutdown: %v", err)
	}
	// Para el worker del webhook ANTES de cerrar SQLite (la DLQ escribe en BD).
	webhookNotifier.Close()
	if emailNotifier != nil {
		if err := emailNotifier.Close(); err != nil {
			log.Printf("email close: %v", err)
		}
	}
	if err := database.Close(); err != nil {
		log.Printf("sqlite close: %v", err)
	}
	log.Println("apagado limpio")
}

// spaHandler sirve la SPA embebida: fichero si existe, index.html si no
// (fallback de rutas del cliente). Cache-Control: index.html y sw.js siempre
// se revalidan (no-cache) para que un despliegue nuevo se vea al recargar;
// /assets/* es inmutable (Vite les pone hash en el nombre — si el hash cambia,
// es un fichero distinto); el resto (iconos, manifest) con caché corta.
// indexOverride, si no está vacío, sustituye al index.html del FS (tracker
// GoatCounter de la demo, gcIndexOverride).
func spaHandler(fsys http.FileSystem, indexOverride []byte) http.Handler {
	fileSrv := http.FileServer(fsys)
	// serveIndex sirve el index: override de la demo si lo hay, o el del FS.
	serveIndex := func(w http.ResponseWriter, r *http.Request) {
		if len(indexOverride) > 0 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(indexOverride)
			return
		}
		r.URL.Path = "/"
		fileSrv.ServeHTTP(w, r)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case path == "/" || path == "/index.html" || path == "/sw.js":
			w.Header().Set("Cache-Control", "no-cache")
		case strings.HasPrefix(path, "/assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "public, max-age=3600")
		}
		switch {
		case path == "/" || path == "/index.html":
			serveIndex(w, r)
		default:
			if _, err := fsys.Open(path); err != nil {
				// fallback SPA: cualquier ruta no encontrada devuelve index.html
				serveIndex(w, r)
				return
			}
			fileSrv.ServeHTTP(w, r)
		}
	})
}

// indexOverride prepara el index.html servido a la SPA: inyecta la ruta base
// (window.__EASYZFS_BASE__) en modo integrado (ProxMenux, #188) y el tracker
// GoatCounter en la demo pública (issue #103). Se inyecta en RUNTIME y no en
// build para que el asset oficial de cada release sirva para cualquier
// instalación. Devuelve nil para servir el index tal cual (sin cambios).
func indexOverride(cfg *config.Config, fsys fs.FS) []byte {
	base := cfg.BasePath // "/plugins/easyzfs" o ""
	tracker := cfg.Demo && os.Getenv("GC_ORIGIN") != ""
	if base == "" && !tracker {
		return nil
	}
	raw, err := fs.ReadFile(fsys, "index.html")
	if err != nil {
		log.Printf("index: no pude leer index.html, sin inyección: %v", err)
		return nil
	}
	out := raw
	if base != "" {
		snippet := fmt.Sprintf("<script>window.__EASYZFS_BASE__=%q;</script>", base+"/")
		out = bytes.Replace(out, []byte("</head>"), []byte(snippet+"</head>"), 1)
	}
	if tracker {
		origin := strings.TrimRight(os.Getenv("GC_ORIGIN"), "/")
		snippet := `<script>window.goatcounter={path:function(p){return '/demo'+p}}</script>` +
			`<script async data-goatcounter="` + origin + `/count" src="` + origin + `/count.js"></script>`
		out = bytes.Replace(out, []byte("</head>"), []byte(snippet+"</head>"), 1)
	}
	if len(out) == len(raw) {
		log.Printf("index: index.html sin </head>, inyección omitida")
		return nil
	}
	if base != "" {
		log.Printf("modo integrado: ruta base %s/", base)
	}
	if tracker {
		log.Printf("gc: tracker GoatCounter activo en la demo (%s)", strings.TrimRight(os.Getenv("GC_ORIGIN"), "/"))
	}
	return out
}
