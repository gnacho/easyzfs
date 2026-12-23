// Package updater — actualización de EasyZFS desde releases semver del repo
// público gnacho/easyzfs (patrón app-auto-update).
//
// Arquitectura (la misma que NetPulse, ya validada):
//   - El proceso corre como el usuario 'easyzfs' SIN permisos de escritura
//     sobre /usr/local/bin/easyzfs (root).
//   - El updater solo DETECTA (semver vs la release más reciente) y DESCARG A+
//     VALIDA el binario nuevo a $DATA_DIR/update/easyzfs.new (escribible por el
//     servicio), tocando después el flag $DATA_DIR/update/.restart-me.
//   - Una unit systemd 'easyzfs-update.path' (root) vigila el flag: instala el
//     binario nuevo sobre /usr/local/bin/easyzfs y reinicia el servicio.
//
// La validación de la descarga la hace creativeprojects/go-selfupdate con
// ChecksumValidator{UniqueFilename: "checksums.txt"} (el checksums.txt único
// del release, que goreleaser/el workflow publica).
package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	selfupdate "github.com/creativeprojects/go-selfupdate"
	"github.com/Masterminds/semver/v3"

	"easyzfs/deploy"
)

const (
	repoSlug     = "gnacho/easyzfs"
	checksumsFile = "checksums.txt" // fichero único con los hashes de TODOS los assets
	notesMax     = 600
)

// Rutas de las units systemd que aplican el update tras tocar el flag
// .restart-me. Si no existen, el updater puede descargar el binario nuevo
// pero no reiniciar el servicio.
const (
	restartPathUnit    = "/etc/systemd/system/easyzfs-update.path"
	restartServiceUnit = "/etc/systemd/system/easyzfs-update.service"
)

var (
	rxHeading = regexp.MustCompile(`(?m)^#{1,4}\s+.*$`)
	rxBold    = regexp.MustCompile(`\*\*`)
)

// Status — respuesta de GET /api/update/status.
type Status struct {
	Current           string `json:"current"`
	Latest            string `json:"latest"`
	Available         bool   `json:"available"`
	InProgress        bool   `json:"inProgress,omitempty"`
	Progress          *Progress `json:"progress,omitempty"`
	ReleaseNotes      string `json:"releaseNotes,omitempty"`
	ReleaseURL        string `json:"releaseUrl,omitempty"`
	RestartConfigured bool   `json:"restartConfigured"`
	// DevBuild indica que el binario en ejecución NO es una release (prerelease
	// semver o versión no semver, p.ej. 'dev' o un build local). Con las viejas
	// previews '2.9.99-*' la comparación semver las deja por encima de toda
	// release y Available queda false para siempre (#155): la UI debe decir
	// "build de desarrollo" y señalar Latest en lugar de "estás al día".
	DevBuild bool `json:"devBuild,omitempty"`
	// RollbackVersion — versión a la que volvería /api/update/rollback, vacío
	// si no hay copia del binario anterior. Vacío es el estado NORMAL hasta
	// que la unit aplica su primera actualización, y en hosts instalados antes
	// de que la unit guardase la copia se queda vacío hasta reinstalar: la UI
	// no debe ofrecer un rollback que no existe (#229).
	RollbackVersion string `json:"rollbackVersion,omitempty"`
	// AutoUpdate - auto-update semanal: interruptor, timer instalado y última
	// pasada (#434). nil sin directorio de actualización.
	AutoUpdate *AutoUpdate `json:"autoUpdate,omitempty"`
	// UpdateFailed - última versión que no arrancó y se retiró sola (#434).
	UpdateFailed *UpdateFailure `json:"updateFailed,omitempty"`
}

// Progress — paso actual durante un apply.
type Progress struct {
	Step       string `json:"step"`       // "downloading" | "installing" | "restarting"
	Percentage int    `json:"percentage"`  // 0-100 (estimado)
}

// Updater gestiona el chequeo y la descarga de actualizaciones.
type Updater struct {
	current string   // versión local (inyectada por ldflags), sin 'v'
	dataDir string   // DATA_DIR; el binario nuevo y el flag viven en dataDir/update/
	ghToken string   // GITHUB_TOKEN: eleva el límite de GitHub a 5000/h (autenticado)

	// Rutas de las units systemd de reinicio. Inyectables para tests.
	restartPathUnit    string
	restartServiceUnit string
	weeklyTimer        string // timer del auto-update semanal (#434)

	// staleHelpers — helpers root que no son los de esta versión. Inyectable
	// porque mirar /usr/local/libexec de verdad hace que el resultado del test
	// dependa de si la máquina tiene EasyZFS instalado: en el CI no hay nada y
	// en un host de producción sí, y el mismo test diría cosas distintas.
	staleHelpers func() []deploy.State

	mu               sync.Mutex
	currentDevBuild  bool   // el binario en ejecución no es una release (#155)
	currentLatest    string // última versión detectada (cache del último Check)
	currentNotes     string
	currentURL       string
	currentAvailable bool   // disponible calculado en el último Check
	inProgress       bool
	progressStep     string
	progressPct      int

	// Suscriptores del stream /api/update/stream. Notificados en cada cambio
	// de paso/progreso o fin de actualización.
	subs map[chan Status]struct{}
}

// New crea el updater. current es la versión del binario (main.version) y
// ghToken un token GitHub opcional que eleva el límite de la API a 5000/h.
func New(current, dataDir, ghToken string) *Updater {
	return &Updater{
		current:            stripV(current),
		currentDevBuild:    isDevBuild(stripV(current)),
		dataDir:            dataDir,
		ghToken:            ghToken,
		restartPathUnit:    restartPathUnit,
		restartServiceUnit: restartServiceUnit,
		weeklyTimer:        weeklyTimerUnit,
		staleHelpers:       deploy.StaleHelpers,
		subs:               make(map[chan Status]struct{}),
	}
}

func stripV(v string) string {
	if len(v) > 0 && v[0] == 'v' {
		return v[1:]
	}
	return v
}

// isDevBuild detecta un binario que no es una release: prerelease semver
// ('2.9.31-alpha.abc123', las viejas previews '2.9.99-main...' o el formato de
// 'git describe' '2.9.29-3-gabc123') o directamente una versión no semver
// ('dev', un build local sucio). Las releases limpias ('2.9.30') devuelven false.
func isDevBuild(v string) bool {
	if v == "" {
		return true
	}
	ver, err := semver.NewVersion(v)
	if err != nil {
		return true
	}
	return ver.Prerelease() != ""
}

// newUpdater crea una instancia de go-selfupdate con el checksum validator. Si
// hay token, usa un source GitHub autenticado (límite 5000/h); si no, el
// anónimo (60/h). Así el chequeo del servidor no depende del rate-limit.
func (u *Updater) newUpdater() (*selfupdate.Updater, error) {
	cfg := selfupdate.Config{Validator: &selfupdate.ChecksumValidator{UniqueFilename: checksumsFile}}
	if u.ghToken != "" {
		src, err := selfupdate.NewGitHubSource(selfupdate.GitHubConfig{APIToken: u.ghToken})
		if err != nil {
			return nil, fmt.Errorf("updater: source: %w", err)
		}
		cfg.Source = src
	}
	return selfupdate.NewUpdater(cfg)
}

func truncateReleaseNotes(body string) string {
	if body == "" {
		return ""
	}
	cleaned := rxHeading.ReplaceAllString(body, "")
	cleaned = rxBold.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	if len(cleaned) <= notesMax {
		return cleaned
	}
	cut := cleaned[:notesMax]
	if idx := strings.LastIndexAny(cut, " \n\r\t"); idx > 0 {
		cut = cut[:idx]
	}
	return cut + "…"
}

// updateDir — directorio escribible por el servicio para el binario nuevo y el flag.
func (u *Updater) updateDir() string { return filepath.Join(u.dataDir, "update") }

// RestartFlag — ruta del flag que vigila easyzfs-update.path.
func (u *Updater) RestartFlag() string { return filepath.Join(u.updateDir(), ".restart-me") }

// PendingApply — registro efímero de la actualización en curso para confirmación
// post-reinicio. Se escribe antes de Apply y se consume en el siguiente arranque.
type PendingApply struct {
	FromVersion string `json:"fromVersion"`
	ToVersion   string `json:"toVersion"`
	StartedAt   int64  `json:"startedAt"`
}

func (u *Updater) pendingFile() string { return filepath.Join(u.updateDir(), ".pending-apply") }

// WritePendingApply guarda el registro antes de aplicar. Si el apply falla, el
// archivo se borra; si triunfa, el siguiente arranque lo consume.
func (u *Updater) WritePendingApply(from, to string) error {
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		return err
	}
	b, _ := json.Marshal(PendingApply{FromVersion: from, ToVersion: to, StartedAt: time.Now().UnixMilli()})
	return os.WriteFile(u.pendingFile(), b, 0o644)
}

// ConsumePendingApply lee el registro pendiente y, si la versión actual es
// distinta de la registrada (el update triunfó), devuelve los datos y borra
// el archivo. Si la versión NO cambió (falló), borra el archivo y devuelve nil.
// Si no hay archivo, devuelve nil.
func (u *Updater) ConsumePendingApply() *PendingApply {
	data, err := os.ReadFile(u.pendingFile())
	if err != nil {
		return nil
	}
	var p PendingApply
	if err := json.Unmarshal(data, &p); err != nil {
		os.Remove(u.pendingFile())
		return nil
	}
	if p.FromVersion != u.current {
		// El update triunfó: confirmar y borrar. "to" es la versión que corre
		// ahora, no la registrada: si la versión cambió por otra vía, la
		// registrada no es la instalada (#415).
		os.Remove(u.pendingFile())
		p.ToVersion = u.current
		return &p
	}
	// La versión no cambió (falló o rollback): borrar sin confirmar
	os.Remove(u.pendingFile())
	return nil
}

// ClearPendingApply borra el archivo de pending (usado cuando el apply falla).
func (u *Updater) ClearPendingApply() {
	os.Remove(u.pendingFile())
}

// NewBinary — ruta donde el updater deja el binario nuevo descargado y validado.
func (u *Updater) NewBinary() string { return filepath.Join(u.updateDir(), "easyzfs.new") }

// PrevBinary — copia del binario que estaba instalado, que guarda
// deploy/easyzfs-apply.sh justo antes de sobrescribirlo. Es lo ÚNICO a lo que
// se puede volver: el proceso corre como el usuario del servicio y no puede
// leer ni copiar INSTALL_BIN por su cuenta, así que si la unit no hizo la
// copia, no hay rollback (#229).
func (u *Updater) PrevBinary() string { return filepath.Join(u.updateDir(), "easyzfs.prev") }

// prevVersionFile — versión que tenía esa copia, escrita por la misma unit.
func (u *Updater) prevVersionFile() string { return u.PrevBinary() + ".version" }

// RollbackFlag — bandera que easyzfs-update.path vigila para volver atrás.
// El trabajo con privilegios (validar, instalar, reiniciar) lo hace la unit;
// aquí solo se pide.
func (u *Updater) RollbackFlag() string { return filepath.Join(u.updateDir(), ".rollback-me") }

// rollbackTarget — versión a la que volvería el rollback, "" si no hay copia
// utilizable. Comprobaciones baratas (existe, no vacío, con bit de ejecución):
// que el binario arranque de verdad lo prueba Rollback() antes de pedir nada,
// porque Status lo consulta la UI en bucle y no va a lanzar un proceso por eso.
func (u *Updater) rollbackTarget() string {
	st, err := os.Stat(u.PrevBinary())
	if err != nil || st.Size() == 0 || st.Mode()&0o111 == 0 {
		return ""
	}
	v, err := os.ReadFile(u.prevVersionFile())
	if err != nil || len(strings.TrimSpace(string(v))) == 0 {
		return "unknown"
	}
	return strings.TrimSpace(string(v))
}

// IsRestartConfigured indica si las units systemd que reinician el servicio
// tras un update están instaladas. Sin ellas el updater puede descargar el
// binario nuevo pero no aplicarlo.
func (u *Updater) IsRestartConfigured() bool {
	if _, err := os.Stat(u.restartPathUnit); err != nil {
		return false
	}
	if _, err := os.Stat(u.restartServiceUnit); err != nil {
		return false
	}
	return true
}

func (u *Updater) isRestartConfigured() bool { return u.IsRestartConfigured() }

// Status devuelve el estado actual (último resultado del Check; sin red).
func (u *Updater) Status() Status {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.statusLocked()
}

// statusLocked construye el Status sin adquirir el mutex. Llamar con mu.
func (u *Updater) statusLocked() Status {
	s := Status{Current: u.current, Latest: u.currentLatest, Available: u.currentAvailable, InProgress: u.inProgress, ReleaseNotes: u.currentNotes, ReleaseURL: u.currentURL, RestartConfigured: u.isRestartConfigured(), DevBuild: u.currentDevBuild, RollbackVersion: u.rollbackTarget(), AutoUpdate: u.AutoUpdateState(), UpdateFailed: u.LastFailure()}
	if u.inProgress && u.progressStep != "" {
		s.Progress = &Progress{Step: u.progressStep, Percentage: u.progressPct}
	}
	return s
}

// Subscribe registra un canal para recibir el Status en cada cambio del
// update en curso (progreso SSE). El cancel devuelto lo retira.
func (u *Updater) Subscribe() (<-chan Status, func()) {
	ch := make(chan Status, 8)
	u.mu.Lock()
	u.subs[ch] = struct{}{}
	u.mu.Unlock()
	cancel := func() {
		u.mu.Lock()
		delete(u.subs, ch)
		u.mu.Unlock()
	}
	return ch, cancel
}

// broadcastLocked emite el estado a todos los suscriptores sin bloquear
// (un cliente lento pierde el evento; el siguiente lo corrige). Llamar con mu.
func (u *Updater) broadcastLocked() {
	st := u.statusLocked()
	for ch := range u.subs {
		select {
		case ch <- st:
		default:
		}
	}
}

// setProgress fija el paso y porcentaje del apply y notifica a los
// suscriptores SSE (si los hay).
func (u *Updater) setProgress(step string, pct int) {
	u.mu.Lock()
	u.progressStep = step
	u.progressPct = pct
	u.broadcastLocked()
	u.mu.Unlock()
}

// Check consulta GitHub y devuelve si hay una release semver más reciente.
// No aplica nada. Se puede llamar bajo demanda (botón) o en un ticker.
func (u *Updater) Check(ctx context.Context) (Status, error) {
	// NO tocar u.inProgress aquí: esa bandera la poseen Apply/Rollback (son
	// los únicos que pueden estar "en curso"). inProgress es estado solo en
	// memoria (arranca en false en cada arranque del proceso), así que no
	// existe un "inProgress colgado" real que este Check deba limpiar; lo
	// único que conseguía era pisar la bandera de un Apply/Rollback genuino
	// si un Check (botón manual o el ticker de 24h) se solapaba en el tiempo,
	// rompiendo la guarda de "no hay dos operaciones a la vez" (bug #203).
	up, err := u.newUpdater()
	if err != nil {
		return Status{Current: u.current}, fmt.Errorf("updater: config: %w", err)
	}

	latest, found, err := up.DetectLatest(ctx, selfupdate.ParseSlug(repoSlug))
	if err != nil {
		return Status{Current: u.current}, fmt.Errorf("updater: detect: %w", err)
	}
	if !found {
		return Status{Current: u.current, Latest: u.current, Available: false}, nil
	}

	latestV := stripV(latest.Version())
	notes := truncateReleaseNotes(latest.ReleaseNotes)
	releaseURL := latest.URL

	// Comparación semver defensiva: si la versión local no es semver válido
	// (p.ej. 'dev' o un build local), se considera al día solo si coincide la
	// cadena; en caso contrario hay versión nueva.
	available := false
	cur, curErr := semver.NewVersion(u.current)
	lat, latErr := semver.NewVersion(latestV)
	if curErr != nil {
		available = latErr == nil && latestV != "" && latestV != u.current
	} else if latErr == nil {
		available = lat.GreaterThan(cur)
	} else {
		available = latestV != "" && latestV != u.current
	}

	u.mu.Lock()
	u.currentLatest = latestV
	u.currentNotes = notes
	u.currentURL = releaseURL
	u.currentAvailable = available
	u.mu.Unlock()

	return Status{Current: u.current, Latest: latestV, Available: available, ReleaseNotes: notes, ReleaseURL: releaseURL, RestartConfigured: u.isRestartConfigured(), DevBuild: u.currentDevBuild}, nil
}

// Start lanza el chequeo inicial y un ticker de 24 h (patrón NetPulse/Pulse):
// el estado se cachea y /api/update/status lo lee sin tocar GitHub, de modo
// que el límite de 60/h de la API no se agota. El ticker muere con ctx.
func (u *Updater) Start(ctx context.Context) {
	go func() {
		doCheck := func() {
			checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			u.Check(checkCtx)
		}
		doCheck()
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				doCheck()
			}
		}
	}()
}

// Apply descarga+valida el binario nuevo a $DATA_DIR/update/easyzfs.new y toca
// el flag .restart-me. Devuelve error si ya hay un apply en curso. El proceso
// NO se reinicia a sí mismo: la unit systemd .path hace install+restart.
func (u *Updater) Apply(ctx context.Context) error {
	u.mu.Lock()
	if u.inProgress {
		u.mu.Unlock()
		return errors.New("updater: apply ya en curso")
	}
	u.inProgress = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.inProgress = false
		u.broadcastLocked()
		u.mu.Unlock()
	}()

	up, err := u.newUpdater()
	if err != nil {
		return fmt.Errorf("updater: config: %w", err)
	}
	latest, found, err := up.DetectLatest(ctx, selfupdate.ParseSlug(repoSlug))
	if err != nil {
		return fmt.Errorf("updater: detect: %w", err)
	}
	if !found {
		return errors.New("updater: no hay versión más reciente")
	}
	// ¿Es realmente más reciente? (comparación semver defensiva, sin panic).
	latestV := stripV(latest.Version())
	cur, curErr := semver.NewVersion(u.current)
	lat, latErr := semver.NewVersion(latestV)
	newer := false
	if curErr != nil {
		newer = latErr == nil && latestV != "" && latestV != u.current
	} else if latErr == nil {
		newer = lat.GreaterThan(cur)
	} else {
		newer = latestV != "" && latestV != u.current
	}
	if !newer {
		return errors.New("updater: no hay versión más reciente")
	}

	if err := u.stage(latestV, func(dst string) error { return up.UpdateTo(ctx, latest, dst) }); err != nil {
		return err
	}
	log.Printf("[easyzfs] actualización %s descargada y validada → %s (flag .restart-me)", latestV, u.NewBinary())
	return nil
}

// stage deja el binario nuevo en NewBinary con download y toca el flag de
// reinicio. Registra antes el pending-apply y lo BORRA si algo falla: si se
// quedaba, la siguiente vez que cambiara la versión por otra vía (timer
// semanal, reinstalación) el aviso "actualizado a vX" nombraba la versión de
// este intento fallido (#415).
func (u *Updater) stage(latestV string, download func(dst string) error) (err error) {
	// Registrar pending apply para confirmación post-reinicio
	if werr := u.WritePendingApply(u.current, latestV); werr != nil {
		log.Printf("updater: no se pudo escribir pending-apply: %v", werr)
	}
	defer func() {
		if err != nil {
			u.ClearPendingApply()
		}
	}()

	// Descarga + validación + descompresión a un path temporal, y lo movemos al
	// destino escribible por el servicio. UpdateTo espera el path del ejecutable
	// final; le pasamos el destino real y descargamos a un fichero del updateDir.
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		return fmt.Errorf("updater: mkdir: %w", err)
	}
	// UpdateTo aplica sobre el path indicado. Como el proceso no es root, el
	// destino NO puede ser /usr/local/bin/easyzfs: usamos dataDir/update y que
	// la unit .path haga el install.
	//
	// La librería (update.Apply) hace rename(target, target.old) antes de mover
	// el nuevo: con un target inexistente el rename falla (ENOENT). Creamos un
	// placeholder para que el swap funcione en el primer apply.
	if err := os.WriteFile(u.NewBinary(), nil, 0o755); err != nil {
		return fmt.Errorf("updater: placeholder: %w", err)
	}

	// Progreso: descargando + validando (go-selfupdate hace todo en UpdateTo)
	u.setProgress("downloading", 30)

	if err := download(u.NewBinary()); err != nil {
		return fmt.Errorf("updater: apply: %w", err)
	}
	if err := os.Chmod(u.NewBinary(), 0o755); err != nil {
		return fmt.Errorf("updater: chmod: %w", err)
	}

	// Progreso: instalando (binario descargado y verificado)
	u.setProgress("installing", 70)

	flag := u.RestartFlag()
	if err := os.WriteFile(flag, []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
		return fmt.Errorf("updater: flag: %w", err)
	}

	// Progreso: listo (el .path hará el restart)
	u.setProgress("restarting", 100)

	return nil
}

// ---- readiness checks (#30) ----

// Plan — resultado de la comprobación pre-vuelo antes de aplicar.
type Plan struct {
	CanApply bool    `json:"canApply"`
	Checks   []Check `json:"checks"`
}

// Check — una comprobación individual con estado y descripción.
type Check struct {
	ID      string `json:"id"`
	Status  string `json:"status"` // "pass" | "warn" | "fail"
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// stale — los helpers que no son los de esta versión. Un Updater construido a
// mano (sin New) no tiene la función puesta: eso no puede dejar el Plan sin
// comprobaciones ni hacerlo explotar, así que se trata como "nada que decir".
func (u *Updater) stale() []deploy.State {
	if u.staleHelpers == nil {
		return nil
	}
	return u.staleHelpers()
}

// Plan — comprobaciones pre-vuelo locales (espacio, permisos, concurrencia).
func (u *Updater) Plan() Plan {
	u.mu.Lock()
	inProgress := u.inProgress
	u.mu.Unlock()

	checks := []Check{
		{ID: "disk_space", Status: "pass", Title: "Disk space", Summary: "Enough space for the download."},
		{ID: "write_perms", Status: "pass", Title: "Write permissions", Summary: "Data directory is writable."},
		{ID: "no_concurrent", Status: "pass", Title: "No update in progress", Summary: "No other update is running."},
		{ID: "restart_ready", Status: "pass", Title: "Restart mechanism", Summary: "systemd path unit is installed and will apply the update."},
		{ID: "helpers", Status: "pass", Title: "Privileged helpers", Summary: "The root helpers on disk are the ones this version ships."},
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs(u.dataDir, &st); err == nil {
		freeMB := st.Bavail * uint64(st.Bsize) / 1024 / 1024
		if freeMB < 50 {
			checks[0].Status = "fail"
			checks[0].Summary = fmt.Sprintf("Only %d MB free in %s (need at least 50 MB).", freeMB, u.dataDir)
		}
	}

	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		checks[1].Status = "fail"
		checks[1].Summary = fmt.Sprintf("Cannot write to %s: %v", u.updateDir(), err)
	}

	if inProgress {
		checks[2].Status = "fail"
		checks[2].Summary = "An update is already in progress."
	}

	if !u.IsRestartConfigured() {
		checks[3].Status = "fail"
		checks[3].Summary = "The systemd restart unit is missing; install easyzfs-update.path/service or restart manually."
	}

	// Los helpers root tienen que ser los de ESTA versión. En un host anterior
	// a #290 la sincronización automática no puede arrancar sola: quien aplica
	// la actualización es el easyzfs-apply.sh instalado, y el viejo no
	// sincroniza nada, ni siquiera a sí mismo. El binario se actualiza, los
	// helpers se quedan, y la única salida es volver a pasar el instalador.
	// Por eso esto se avisa en vez de intentar arreglarlo desde aquí: el
	// servicio no corre como root y no puede escribir en /usr/local/libexec.
	//
	// Es "warn" y no "fail": un helper viejo no impide actualizar, y de hecho
	// actualizar (con el instalador) es lo que lo arregla. Bloquear la
	// actualización por esto dejaría al host atascado justo en la versión que
	// tiene el problema.
	if stale := u.stale(); len(stale) > 0 {
		var falta, viejos []string
		for _, h := range stale {
			if h.Status == deploy.StateMissing {
				falta = append(falta, h.Path)
			} else {
				viejos = append(viejos, h.Path)
			}
		}
		var partes []string
		if len(viejos) > 0 {
			partes = append(partes, "from another version: "+strings.Join(viejos, ", "))
		}
		if len(falta) > 0 {
			partes = append(partes, "not installed: "+strings.Join(falta, ", "))
		}
		checks[4].Status = "warn"
		checks[4].Summary = "Root helpers do not match the running version (" +
			strings.Join(partes, "; ") + "). Re-run the installer to refresh them: " +
			"curl -fsSL https://raw.githubusercontent.com/gnacho/easyzfs/main/deploy/install.sh | bash"
	}

	canApply := true
	for _, c := range checks {
		if c.Status == "fail" {
			canApply = false
			break
		}
	}
	return Plan{CanApply: canApply, Checks: checks}
}

// ---- rollback (#29) ----

// Rollback restaura el binario anterior (.old) y toca el flag para que la unit
// systemd lo instale y reinicie.
func (u *Updater) Rollback() error {
	u.mu.Lock()
	if u.inProgress {
		u.mu.Unlock()
		return errors.New("rollback: operation already in progress")
	}
	u.inProgress = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.inProgress = false
		u.mu.Unlock()
	}()

	if !u.IsRestartConfigured() {
		return errors.New("rollback: las units de reinicio no están instaladas; reinstala easyzfs-update.path/service")
	}
	target := u.rollbackTarget()
	if target == "" {
		return errors.New("rollback: no hay copia del binario anterior (se guarda al aplicar la siguiente actualización)")
	}
	// Prueba de vida ANTES de pedir nada: la unit volverá a comprobarlo, pero
	// si está roto es mejor decirlo aquí, con el servicio todavía en marcha y
	// con una interfaz desde la que leerlo, que dejar que falle una unit
	// oneshot y que el usuario se quede mirando un reinicio que no llega.
	//
	// El criterio NO es "sale 0": los binarios anteriores a la opción -version
	// salen con 2 (flag desconocido en Go) y son válidos, y son justo los que
	// encuentra el primer rollback de un host que viene de una versión antigua.
	// Lo que descalifica a un fichero es que no se pueda ejecutar, y eso en Go
	// se distingue solo: un ELF roto, truncado o de otra arquitectura devuelve
	// un error del sistema ("exec format error"), no un *exec.ExitError.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, u.PrevBinary(), "-version").CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		return fmt.Errorf("rollback: la copia %s no arranca (%v): %s",
			u.PrevBinary(), err, strings.TrimSpace(string(out)))
	}
	if err := os.WriteFile(u.RollbackFlag(), []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
		return fmt.Errorf("rollback: flag: %w", err)
	}
	log.Printf("[easyzfs] rollback solicitado a la versión %s (%s); easyzfs-update.path instala y reinicia",
		target, u.PrevBinary())
	return nil
}
