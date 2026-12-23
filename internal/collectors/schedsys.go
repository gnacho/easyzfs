// schedsys.go — colector de tareas del sistema (SOLO LECTURA): timers de
// systemd (`systemctl list-timers --all --output=json`) y cron (crontab del
// usuario del servicio o de root vía sudo, /etc/crontab, /etc/cron.d/* y los
// directorios cron.{hourly,daily,weekly,monthly} como @hourly/@daily/…).
// Tolerante a fallos: sin systemd o sin cron devuelve lista vacía (solo log).
package collectors

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"easyzfs/internal/executil"
	"easyzfs/internal/model"
)

const schedsysInterval = 5 * time.Minute

// SchedSysCollector — caché de temporizadores del sistema.
type SchedSysCollector struct {
	mu      sync.RWMutex
	timers  []model.SysTimer
	systemd bool // systemd disponible como init (systemctl + /run/systemd/system)
}

// SystemdAvailable — systemd operativo como sistema de init: systemctl en
// PATH Y directorio de runtime /run/systemd/system (ausente en contenedores,
// WSL o inits alternativos aunque systemctl exista).
func SystemdAvailable() bool {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return false
	}
	st, err := os.Stat("/run/systemd/system")
	return err == nil && st.IsDir()
}

// NewSchedSysCollector crea el colector de tareas del sistema.
func NewSchedSysCollector() *SchedSysCollector { return &SchedSysCollector{} }

// Name implementa Collector.
func (c *SchedSysCollector) Name() string { return "schedsys" }

// Run — bucle con ticker (patrón del skill); nunca falla en fatal.
func (c *SchedSysCollector) Run(ctx context.Context) {
	c.collectOnce(ctx)
	t := time.NewTicker(schedsysInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.collectOnce(ctx)
		}
	}
}

// SysTimers — caché de temporizadores (copia defensiva).
func (c *SchedSysCollector) SysTimers() []model.SysTimer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.SysTimer, len(c.timers))
	copy(out, c.timers)
	return out
}

// SystemdAvailable implementa SysTimerProvider: si el sistema tiene systemd.
func (c *SchedSysCollector) SystemdAvailable() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.systemd
}

// Refresh — fuerza una pasada inmediata (tras editar/migrar una tarea).
func (c *SchedSysCollector) Refresh(ctx context.Context) { c.collectOnce(ctx) }

// collectOnce refresca la caché; cada fuente es independiente y best-effort.
// Solo se conservan las tareas relacionadas con ZFS (ver isZFSTask): el resto
// del sistema (logrotate, apt, xfs/e2scrub…) es ruido para esta app.
func (c *SchedSysCollector) collectOnce(ctx context.Context) {
	out := []model.SysTimer{}
	for _, t := range append(c.systemdTimers(ctx), c.cronEntries(ctx)...) {
		if isZFSTask(t) {
			out = append(out, t)
		}
	}
	// OnCalendar solo de las tareas ZFS (pocas): 'systemctl show' por unidad.
	fillCalendars(out, func(unit string) string { return timerOnCalendar(ctx, unit) })
	c.mu.Lock()
	c.timers = out
	c.systemd = SystemdAvailable()
	c.mu.Unlock()
}

// fillCalendars — completa el OnCalendar de los timers de systemd y decide
// cuáles se pueden editar. Recibe el lector como parámetro para poder probar
// la regla sin systemd delante.
//
// Sin spec de calendario el timer es monotónico (OnUnitActiveSec, OnBootSec) y
// el editor solo sabe escribir OnCalendar: añadir uno NO sustituye al
// disparador monotónico, suma un segundo y la unidad dispararía por los dos.
// Esos se muestran, pero no se ofrece editarlos.
func fillCalendars(timers []model.SysTimer, calendar func(unit string) string) {
	for i := range timers {
		if timers[i].Source != "systemd" {
			continue
		}
		if timers[i].Schedule == "" {
			timers[i].Schedule = calendar(timers[i].Name)
		}
		if timers[i].Schedule == "" {
			timers[i].Editable = false
		}
	}
}

// timerCalendarArgs — invocación que lee el calendario de un timer. Va aparte
// para fijarla en un test: 'systemctl show' de una propiedad que no existe
// responde cadena vacía con estado 0, así que equivocar el nombre no se nota.
func timerCalendarArgs(unit string) []string {
	return []string{"show", "-p", "TimersCalendar", "--value", unit}
}

// timerOnCalendar — OnCalendar actual de un timer.
//
// La propiedad es TimersCalendar, NO OnCalendar: "OnCalendar" es el nombre de
// la directiva del fichero de unidad y 'systemctl show -p OnCalendar' responde
// cadena vacía con estado 0, así que el fallo es mudo (medido en systemd 257 y
// 262; nunca ha funcionado en ninguna versión). Forma real:
//
//	{ OnCalendar=Mon *-*-* 00:00:00 ; next_elapse=Mon 2026-12-28 00:00:00 CET }
//
// El spec lleva espacios dentro, el separador es " ; next_elapse=" y una
// unidad con varias directivas OnCalendar imprime una línea por entrada.
// Vacío = timer monotónico (OnUnitActiveSec/OnBootSec) o sin disparador de
// calendario; eso lo decide TimersMonotonic, que esta app no sabe editar.
func timerOnCalendar(ctx context.Context, unit string) string {
	out, err := executil.RunDirect(ctx, 5*time.Second, "systemctl", timerCalendarArgs(unit)...)
	if err != nil {
		return ""
	}
	return parseTimersCalendar(string(out))
}

// parseTimersCalendar — specs OnCalendar de la propiedad TimersCalendar, en
// una cadena separada por comas si hay varios (igual que acepta el editor).
func parseTimersCalendar(out string) string {
	specs := []string{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		_, rest, ok := strings.Cut(line, "OnCalendar=")
		if !ok {
			continue
		}
		// Hasta el " ; next_elapse=…" o, si no estuviera, hasta el cierre.
		if i := strings.Index(rest, " ; "); i >= 0 {
			rest = rest[:i]
		}
		if spec := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "}")); spec != "" {
			specs = append(specs, spec)
		}
	}
	return strings.Join(specs, ", ")
}

// zfsTaskRe — una tarea del sistema "es ZFS" si su unidad, comando u origen
// mencionan zfs/zpool o las herramientas clásicas del ecosistema (sanoid,
// syncoid, znapzend, zrepl, zed, zfs-auto-snapshot). Deliberadamente NO se
// filtra por "scrub"/"snapshot" a secas: xfs_scrub_all y e2scrub_all no son ZFS.
var zfsTaskRe = regexp.MustCompile(`(?i)\b(zfs|zpool|zed|sanoid|syncoid|znapzend|zrepl|zfs-auto-snap[a-z-]*)\b`)

// isZFSTask decide si una tarea del sistema está relacionada con ZFS.
func isZFSTask(t model.SysTimer) bool {
	return zfsTaskRe.MatchString(t.Name) ||
		zfsTaskRe.MatchString(t.Command) ||
		zfsTaskRe.MatchString(t.Schedule)
}

// sysdTimerJSON — subconjunto tolerante de `systemctl list-timers --output=json`
// (encoding/json casa las claves sin distinguir mayúsculas).
//
// `next` y `last` son NÚMEROS: µs epoch, o `null` si el timer no tiene próxima
// ejecución o no se ha disparado nunca. No son strings en ninguna versión: la
// tabla se rellena con celdas TABLE_TIMESTAMP y el codificador JSON de systemd
// las emite como entero desde que existe la salida JSON (idéntico en v247,
// v249, v252, v254, v255 y v256, src/shared/format-table.c).
//
// Las otras dos columnas se ignoran A PROPÓSITO, no por olvido: `left` es el
// MISMO instante que `next` con otro formato de texto, y `passed` es un
// timestamp MONOTÓNICO (tiempo desde el arranque, TABLE_TIMESTAMP_RELATIVE_MONOTONIC
// en v256), no la duración que su nombre sugiere. Medido en un host con 35 días
// de uptime: `passed` daba 3.0e12 µs para un timer disparado hace 15 minutos.
type sysdTimerJSON struct {
	Next      json.RawMessage `json:"next"`
	Last      json.RawMessage `json:"last"`
	Unit      string          `json:"unit"`
	Activates string          `json:"activates"`
}

// sysdTime convierte los µs epoch de systemd a RFC3339 en UTC, que es lo que
// manda el resto del API y lo que el front declara esperar de este campo. Antes
// salía como "2006-01-02 15:04:05", hora local del servidor y sin offset: el
// navegador lo reanclaba a SU zona, así que el instante quedaba desplazado por
// la diferencia entre ambas y un timer pendiente se pintaba como ya ejecutado
// (#286). La hora que se ve no cambia; lo que se arregla es el instante del que
// salen "hace N min", "hoy" y "mañana".
func sysdTime(r json.RawMessage) string {
	var usec int64
	if err := json.Unmarshal(r, &usec); err != nil || usec <= 0 {
		// `null` (nunca disparado, o sin próxima ejecución) entra por aquí, y
		// es lo que el contrato representa como cadena vacía.
		return ""
	}
	return time.UnixMicro(usec).UTC().Format(time.RFC3339)
}

// systemdTimers — timers de systemd vía `systemctl list-timers --all
// --output=json`. Si el binario no existe o no soporta JSON, lista vacía + log
// (sin fallback a parsear texto: el formato es localizado y frágil).
func (c *SchedSysCollector) systemdTimers(ctx context.Context) []model.SysTimer {
	out, err := executil.RunDirect(ctx, 10*time.Second,
		"systemctl", "list-timers", "--all", "--output=json")
	if err != nil {
		log.Printf("schedsys: systemctl list-timers: %v", err)
		return nil
	}
	var raw []sysdTimerJSON
	if err := json.Unmarshal(out, &raw); err != nil {
		log.Printf("schedsys: JSON de systemctl list-timers no soportado: %v", err)
		return nil
	}
	timers := make([]model.SysTimer, 0, len(raw))
	for _, t := range raw {
		if t.Unit == "" {
			continue
		}
		timers = append(timers, model.SysTimer{
			Source:   "systemd",
			Name:     t.Unit,
			NextRun:  sysdTime(t.Next),
			LastRun:  sysdTime(t.Last),
			Command:  t.Activates,
			Origin:   "systemctl list-timers",
			Editable: strings.HasSuffix(t.Unit, ".timer"),
		})
	}
	return timers
}

// cronEntries — cron del sistema: `crontab -l` (usuario del servicio; si no,
// root vía sudo -n), /etc/crontab, /etc/cron.d/* y los directorios
// cron.{hourly,daily,weekly,monthly} (sin horario exacto: @hourly/@daily/…).
func (c *SchedSysCollector) cronEntries(ctx context.Context) []model.SysTimer {
	out := []model.SysTimer{}

	// crontab del usuario del servicio (directo) o de root (vía sudo -n).
	if data, err := executil.RunDirect(ctx, 5*time.Second, "crontab", "-l"); err == nil {
		out = append(out, parseCrontab(string(data), "crontab", false)...)
	} else if executil.SudoEnabled() {
		if data, err2 := executil.Run(ctx, 5*time.Second, "crontab", "-l"); err2 == nil {
			out = append(out, parseCrontab(string(data), "crontab (root)", false)...)
		}
	}

	// Ficheros de sistema: incluyen campo de usuario entre schedule y comando.
	for _, f := range cronFiles() {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		out = append(out, parseCrontab(string(data), f, true)...)
	}

	// Directorios de periodicidad fija: no hay horario exacto, solo el periodo.
	for dir, sched := range map[string]string{
		"/etc/cron.hourly":  "@hourly",
		"/etc/cron.daily":   "@daily",
		"/etc/cron.weekly":  "@weekly",
		"/etc/cron.monthly": "@monthly",
	} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue // sin cron instalado o directorio ausente: tolerado
		}
		for _, e := range entries {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			out = append(out, model.SysTimer{
				Source:   "cron",
				Name:     e.Name(),
				Schedule: sched,
				Command:  filepath.Join(dir, e.Name()),
				Origin:   dir,
			})
		}
	}
	return out
}

// cronFiles — /etc/crontab + /etc/cron.d/* (ficheros regulares visibles).
func cronFiles() []string {
	files := []string{}
	if st, err := os.Stat("/etc/crontab"); err == nil && st.Mode().IsRegular() {
		files = append(files, "/etc/crontab")
	}
	matches, _ := filepath.Glob("/etc/cron.d/*")
	for _, m := range matches {
		base := filepath.Base(m)
		if strings.HasPrefix(base, ".") || strings.ContainsAny(base, "~#") {
			continue // ocultos y backups de editores
		}
		if st, err := os.Stat(m); err == nil && st.Mode().IsRegular() {
			files = append(files, m)
		}
	}
	return files
}

// parseCrontab extrae las líneas activas de un crontab: ignora comentarios,
// asignaciones de entorno (VAR=valor) y líneas vacías. Con hasUser=true
// (ficheros de /etc) hay un campo de usuario entre el schedule y el comando.
func parseCrontab(content, origin string, hasUser bool) []model.SysTimer {
	out := []model.SysTimer{}
	editable := strings.HasPrefix(origin, "/etc/")
	lineNo := 0
	for _, line := range strings.Split(content, "\n") {
		lineNo++
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "@") {
			// Forma especial: @daily [@reboot…] [user] comando
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			cmd := fields[1:]
			if hasUser && len(cmd) > 1 {
				cmd = cmd[1:]
			}
			command := strings.Join(cmd, " ")
			out = append(out, model.SysTimer{
				Source: "cron", Name: cronName(command, origin), Schedule: fields[0],
				Command: command, Origin: origin, Line: lineNo, Editable: editable,
			})
			continue
		}
		fields := strings.Fields(line)
		need := 6 // 5 campos de schedule + comando
		if hasUser {
			need = 7 // + campo de usuario
		}
		if len(fields) < need {
			continue // asignación de entorno (VAR=valor) o línea malformada
		}
		if strings.Contains(fields[0], "=") {
			continue // asignación de entorno
		}
		cmd := fields[5:]
		if hasUser {
			cmd = fields[6:]
		}
		schedule := strings.Join(fields[:5], " ")
		command := strings.Join(cmd, " ")
		out = append(out, model.SysTimer{
			Source: "cron", Name: cronName(command, origin), Schedule: schedule,
			Command: command, Origin: origin, Line: lineNo, Editable: editable,
		})
	}
	return out
}

// cronName deriva un nombre legible: base del primer ejecutable del comando.
func cronName(command, origin string) string {
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return origin
	}
	first := filepath.Base(fields[0])
	// Comandos envueltos en shell ("if [ … ]; then /ruta/real; fi"): el
	// primer token es ruido sintáctico; mejor el primer path absoluto.
	switch first {
	case "if", "[", "test", "then", "(", "env":
		for _, f := range fields[1:] {
			if strings.HasPrefix(f, "/") {
				return filepath.Base(f)
			}
		}
		return origin
	}
	return first
}
