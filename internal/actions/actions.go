// Package actions — operaciones ZFS/SMART reales: exec.CommandContext con
// whitelists de nombres, validación de confirm y registro en audit_log.
// Las operaciones largas (scrub, resilver) se LANZAN aquí y se OBSERVAN
// en el colector correspondiente (patrón del skill).
package actions

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"easyzfs/internal/executil"
	"easyzfs/internal/model"
)

// Errores de dominio mapeados a códigos HTTP en httpapi.
var (
	ErrInvalidName      = errors.New("nombre inválido (solo [a-zA-Z0-9_.-/])")
	ErrInvalidDev       = errors.New("dispositivo inválido")
	ErrInvalidTopo      = errors.New("topología inválida")
	ErrInvalidAction    = errors.New("acción inválida")
	ErrInvalidInput     = errors.New("entrada inválida")
	ErrSnapshotNotFound = errors.New("el snapshot no existe; refresca la lista")
	// ErrWrongKey — la passphrase actual no abre el dataset (#417).
	ErrWrongKey = errors.New("la passphrase actual no es correcta")
	// La lista de tareas del sistema se sirve de una caché que se refresca
	// cada 5 minutos, y el usuario además tarda lo suyo en el formulario. Si
	// el fichero cambió por fuera, el número de línea ya no apunta a la misma
	// tarea y reescribirla tocaría OTRO trabajo de cron (#289).
	ErrSysTaskStale = errors.New("la tarea ha cambiado en el fichero; recarga la lista y vuelve a intentarlo")
	// ErrBusy — ya hay en curso una operación que hace lo mismo (scrub o
	// resilver, TRIM, test SMART). El scheduler la trata como omitida y no
	// como fallo: no hay nada roto, solo ha coincidido (#476).
	ErrBusy = errors.New("ya hay una operación igual en curso")
)

// busyMarkers — mensajes de libzfs (libzfs_util.c: EZFS_SCRUBBING,
// EZFS_ERRORSCRUBBING, EZFS_RESILVERING, EZFS_TRIMMING) cuando el pool ya
// está haciendo esa operación.
var busyMarkers = []string{
	"currently scrubbing", "currently error scrubbing",
	"currently resilvering", "currently trimming",
}

// asBusy envuelve err con ErrBusy si es una colisión con una operación en
// curso; si no, lo devuelve tal cual.
func asBusy(err error) error {
	for _, m := range busyMarkers {
		if strings.Contains(err.Error(), m) {
			return fmt.Errorf("%w: %v", ErrBusy, err)
		}
	}
	return err
}

// smartBusyMarker — smartctl -t con un self-test en marcha, en ATA
// (atacmds.cpp) y en NVMe (nvmeprint.cpp). Sale por stdout con exit != 0.
const smartBusyMarker = "without aborting current test"

// lastLine — última línea no vacía de la salida (el motivo de smartctl va al
// final, tras la cabecera de copyright).
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Whitelists de nombres (lección 6 + ejecución segura del skill).
var (
	rePool     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	reDataset  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*(/[a-zA-Z0-9][a-zA-Z0-9_.-]*)*$`)
	reSnapName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)
	reDev      = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,63}$`) // sdb, nvme0n1, ata-XXX…
	// reDevByIDPath — ruta estable completa '/dev/disk/by-id/<nombre>'.
	// Es la forma preferida para el disco NUEVO de un replace: las letras
	// sdX son inestables entre arranques y movimientos de bahía (issue #65).
	// No se admite '/dev/sdX': solo nombres base o rutas by-id.
	reDevByIDPath = regexp.MustCompile(`^/dev/disk/by-id/[a-zA-Z0-9][a-zA-Z0-9_.:-]{0,127}$`)
)

// validNewDev — el destino de un replace/attach puede ser un nombre base
// ('sda', 'nvme0n1', nombre by-id sin ruta) o una ruta '/dev/disk/by-id/…'.
func validNewDev(dev string) bool {
	return reDev.MatchString(dev) || reDevByIDPath.MatchString(dev)
}

// ValidTopos — topologías admitidas al crear/añadir vdevs.
var ValidTopos = map[string]bool{
	"stripe": true, "mirror": true, "raidz1": true, "raidz2": true, "raidz3": true,
}

// DiffEntry — entrada de 'zfs diff -FHt' (un cambio entre dos snapshots).
type DiffEntry struct {
	Type string `json:"type"` // M, + , -, R
	// FileType — qué era el objeto, según get_what() de libzfs_diff.c:
	// F fichero, / directorio, @ enlace simbólico, | FIFO, = socket,
	// B bloque, C carácter, > puerta, P puerto, ? desconocido.
	FileType string `json:"file_type,omitempty"`
	Path     string `json:"path"`
	NewPath  string `json:"new_path,omitempty"`
}

// Service ejecuta operaciones contra el sistema y las audita.
type Service struct {
	db *sql.DB
}

// NewService crea el servicio de acciones.
func NewService(d *sql.DB) *Service {
	return &Service{db: d}
}

// audit registra la acción en audit_log (obligatorio en destructivas).
func (s *Service) audit(ctx context.Context, actor, action, target string, params any, confirmed bool) {
	detail, _ := json.Marshal(params)
	conf := 0
	if confirmed {
		conf = 1
	}
	if _, err := s.db.ExecContext(ctx,
		"INSERT INTO audit_log(ts, actor, action, target, detail, confirmed) VALUES (?,?,?,?,?,?)",
		time.Now().UTC().Format(time.RFC3339), actor, action, target, string(detail), conf); err != nil {
		log.Printf("audit: %v", err)
	}
}

// AuditOnly registra en audit_log acciones administrativas que no ejecutan CLI
// (gestión de usuarios, cambios de ajustes…).
func (s *Service) AuditOnly(ctx context.Context, actor, action, target string, params any) {
	s.audit(ctx, actor, action, target, params, false)
}

// --- Pools ---

// PoolCreate — 'zpool create [-o ashift=N] <name> [topo] <disks...>'.
// confirmed debe ser true solo si el handler validó {"confirm":name}.
// ashift: 0 = automático (no se pasa -o); 9-16 = alineación explícita
// (12 para discos 4K, 13 para algunos NVMe; inmutable tras crear).
func (s *Service) PoolCreate(ctx context.Context, actor, name, topo string, disks []string, ashift int, confirmed bool) error {
	if !rePool.MatchString(name) {
		return ErrInvalidName
	}
	if !ValidTopos[topo] {
		return ErrInvalidTopo
	}
	if ashift != 0 && (ashift < 9 || ashift > 16) {
		return fmt.Errorf("%w: ashift debe estar entre 9 y 16 (o 0 = automático)", ErrInvalidInput)
	}
	args, err := vdevArgs(topo, disks)
	if err != nil {
		return err
	}
	cli := []string{"create"}
	if ashift > 0 {
		cli = append(cli, "-o", fmt.Sprintf("ashift=%d", ashift))
	}
	cli = append(cli, name)
	cli = append(cli, args...)
	params := map[string]any{"topo": topo, "disks": disks, "ashift": ashift}
	s.audit(ctx, actor, "pool.create", name, params, confirmed)
	_, err = executil.Run(ctx, 60*time.Second, "zpool", cli...)
	if err != nil {
		return fmt.Errorf("crear pool: %w", err)
	}
	return nil
}

// PoolImportList — pools importables ('zpool import' sin args, parseo mejor esfuerzo).
func (s *Service) PoolImportList(ctx context.Context) ([]string, error) {
	out, err := executil.Run(ctx, 15*time.Second, "zpool", "import")
	if err != nil && len(out) == 0 {
		return nil, err
	}
	names := []string{}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "pool:") {
			names = append(names, strings.TrimSpace(strings.TrimPrefix(line, "pool:")))
		}
	}
	return names, nil
}

// PoolImport — 'zpool import <name>'.
func (s *Service) PoolImport(ctx context.Context, actor, name string) error {
	if !rePool.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "pool.import", name, nil, false)
	if _, err := executil.Run(ctx, 60*time.Second, "zpool", "import", name); err != nil {
		return fmt.Errorf("importar pool: %w", err)
	}
	return nil
}

// PoolExport — 'zpool export [-f] <name>'; destroy=true → 'zpool destroy' (requiere confirm).
func (s *Service) PoolExport(ctx context.Context, actor, name string, force, destroy bool) error {
	if !rePool.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "pool.export", name,
		map[string]any{"force": force, "destroy": destroy}, true)
	if destroy {
		if _, err := executil.Run(ctx, 60*time.Second, "zpool", "destroy", name); err != nil {
			return fmt.Errorf("destruir pool: %w", err)
		}
		return nil
	}
	args := []string{"export"}
	if force {
		args = append(args, "-f")
	}
	args = append(args, name)
	if _, err := executil.Run(ctx, 60*time.Second, "zpool", args...); err != nil {
		return fmt.Errorf("exportar pool: %w", err)
	}
	return nil
}

// Scrub — 'zpool scrub [-p|-s] <pool>'; se observa en el colector zpool.
func (s *Service) Scrub(ctx context.Context, actor, pool, action string) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	args := []string{"scrub"}
	switch action {
	case "start":
	case "pause":
		args = append(args, "-p")
	case "stop":
		args = append(args, "-s")
	default:
		return ErrInvalidAction
	}
	args = append(args, pool)
	s.audit(ctx, actor, "pool.scrub."+action, pool, nil, false)
	if _, err := executil.Run(ctx, 15*time.Second, "zpool", args...); err != nil {
		if action == "start" {
			err = asBusy(err)
		}
		return fmt.Errorf("scrub %s: %w", action, err)
	}
	return nil
}

// Trim — 'zpool trim <pool>': libera los bloques no usados hacia el SSD.
// No es destructivo ni verifica datos (no confundir con scrub); confirm=false.
func (s *Service) Trim(ctx context.Context, actor, pool string) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "pool.trim", pool, nil, false)
	if _, err := executil.Run(ctx, 15*time.Second, "zpool", "trim", pool); err != nil {
		return fmt.Errorf("trim: %w", asBusy(err))
	}
	return nil
}

// SetAutotrim — 'zpool set autotrim=on|off <pool>': activa/desactiva el TRIM
// continuo del pool (solo aplicable a SSD; en HDD no tiene efecto).
func (s *Service) SetAutotrim(ctx context.Context, actor, pool string, enabled bool) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	val := "off"
	if enabled {
		val = "on"
	}
	s.audit(ctx, actor, "pool.autotrim", pool, map[string]any{"enabled": enabled}, false)
	if _, err := executil.Run(ctx, 15*time.Second, "zpool", "set", "autotrim="+val, pool); err != nil {
		return fmt.Errorf("autotrim: %w", err)
	}
	return nil
}

// CheckpointCreate — 'zpool checkpoint <pool>': punto de restauración del pool
// completo (reversible con 'zpool import --rewind-to-checkpoint'). Mientras
// exista bloquea remove/attach/detach y retiene espacio liberado.
func (s *Service) CheckpointCreate(ctx context.Context, actor, pool string) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "pool.checkpoint.create", pool, nil, true)
	if _, err := executil.Run(ctx, 30*time.Second, "zpool", "checkpoint", pool); err != nil {
		return fmt.Errorf("checkpoint: %w", err)
	}
	return nil
}

// CheckpointDiscard — 'zpool checkpoint -d <pool>': descarta el checkpoint
// (ya no se podrá rebobinar; libera el espacio retenido).
func (s *Service) CheckpointDiscard(ctx context.Context, actor, pool string) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "pool.checkpoint.discard", pool, nil, true)
	if _, err := executil.Run(ctx, 30*time.Second, "zpool", "checkpoint", "-d", pool); err != nil {
		return fmt.Errorf("descartar checkpoint: %w", err)
	}
	return nil
}

// VdevAdd — 'zpool add <pool> [topo] <disks...>'.
// confirmed debe ser true solo si el handler validó {"confirm":pool}.
func (s *Service) VdevAdd(ctx context.Context, actor, pool, topo string, disks []string, confirmed bool) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	if !ValidTopos[topo] {
		return ErrInvalidTopo
	}
	args, err := vdevArgs(topo, disks)
	if err != nil {
		return err
	}
	s.audit(ctx, actor, "pool.vdev.add", pool,
		map[string]any{"topo": topo, "disks": disks}, confirmed)
	_, err = executil.Run(ctx, 60*time.Second, "zpool",
		append([]string{"add", pool}, args...)...)
	if err != nil {
		return fmt.Errorf("añadir vdev: %w", err)
	}
	return nil
}

// VdevAction — 'zpool offline|online|detach <pool> <dev>'.
// offline/online no son destructivos (detach sí: confirmed debe venir validado).
// Nota: detach solo es válido en mirrors (lo restringe el propio zpool).
func (s *Service) VdevAction(ctx context.Context, actor, pool, dev, action string, confirmed bool) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	if !reDev.MatchString(dev) {
		return ErrInvalidDev
	}
	switch action {
	case "offline", "online", "detach":
	default:
		return ErrInvalidAction
	}
	s.audit(ctx, actor, "pool.vdev."+action, pool, map[string]any{"dev": dev}, confirmed)
	if _, err := executil.Run(ctx, 60*time.Second, "zpool", action, pool, dev); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	return nil
}

// VdevSize — tamaño en bytes de un vdev hoja ('zpool list -Hp -v').
// Devuelve 0 si no se encuentra (el llamador decide tolerarlo).
func (s *Service) VdevSize(ctx context.Context, pool, dev string) (uint64, error) {
	if !rePool.MatchString(pool) {
		return 0, ErrInvalidName
	}
	out, err := executil.Run(ctx, 15*time.Second, "zpool", "list", "-Hp", "-v",
		"-o", "name,size", pool)
	if err != nil {
		return 0, fmt.Errorf("vdev size: %w", err)
	}
	return vdevSizeFromList(string(out), dev), nil
}

// vdevSizeFromList — busca el tamaño de un vdev HOJA en la salida de
// 'zpool list -Hp -v -o name,size'. Separado de la ejecución para poder
// probarlo sin un pool delante, que es lo que faltaba para ver el bug de #281.
//
// Con -H, zpool imprime cada vdev con un tabulador delante del nombre:
//
//	if (scripted) (void) printf("\t%s", name);   /* cmd/zpool/zpool_main.c */
//
// así que una línea de vdev parte en TRES campos con el primero vacío, y solo
// la del pool empieza por su nombre:
//
//	TheZBox\t47983374630912
//	\traidz1-0\t47983374630912
//	\tata-ST12000NM0127_ZJV28A7R\t12001328758784
//
// Leer el nombre de f[0] no casaba nunca con un dispositivo, así que la
// función devolvía 0 siempre y la guarda que la usa ("el disco nuevo no puede
// ser más pequeño que el sustituido") no llegó a dispararse jamás.
//
// Dos trampas más de esta salida:
//   - La línea del pool se descarta a propósito: sin descartarla, un pool con
//     el mismo nombre que un disco respondería con el tamaño del pool entero.
//   - Con -H la sangría se aplana a un solo tabulador, así que contenedores
//     ('raidz1-0') y hojas salen idénticos y hay que separarlos por el nombre.
func vdevSizeFromList(out, dev string) uint64 {
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		// Sin tabulador inicial es la línea del pool, no un vdev.
		if !strings.HasPrefix(line, "\t") {
			continue
		}
		f := strings.Split(strings.TrimPrefix(line, "\t"), "\t")
		if len(f) < 2 {
			continue
		}
		name := f[0]
		if name == "" || model.IsContainerVdevName(name) {
			continue
		}
		if name == dev || strings.TrimPrefix(name, "/dev/") == dev {
			sz, _ := strconv.ParseUint(f[1], 10, 64)
			return sz
		}
	}
	return 0
}

// PowerOff — apaga un disco para extracción: 'udisksctl power-off' y, si no
// está disponible, 'hdparm -y' (standby). El handler debe vetar miembros de
// pool y discos montados.
func (s *Service) PowerOff(ctx context.Context, actor, dev string) error {
	if !reDev.MatchString(dev) {
		return ErrInvalidDev
	}
	s.audit(ctx, actor, "disk.poweroff", dev, nil, false)
	if _, err := executil.Run(ctx, 15*time.Second, "udisksctl", "power-off", "-b", "/dev/"+dev); err == nil {
		return nil
	}
	if _, err := executil.Run(ctx, 15*time.Second, "hdparm", "-y", "/dev/"+dev); err != nil {
		return fmt.Errorf("apagar disco: %w", err)
	}
	return nil
}

// IdentifyDisk — hace parpadear el LED de actividad de la bahía leyendo el
// disco de forma continua (dd a /dev/null) durante unos segundos, para
// localizar físicamente qué bahía corresponde al dispositivo antes de
// extraerlo. No hay LED de locate por software sin SES/SGPIO; la actividad
// I/O hace visible la bahía. count = ~10s de lectura a velocidad típica; el
// timeout del contexto corta antes si el disco es lento o problemático.
func (s *Service) IdentifyDisk(ctx context.Context, actor, dev string) error {
	if !reDev.MatchString(dev) {
		return ErrInvalidDev
	}
	s.audit(ctx, actor, "disk.identify", dev, nil, false)
	_, err := executil.Run(ctx, 30*time.Second, "dd", "if=/dev/"+dev, "of=/dev/null", "bs=1M", "count=2048")
	if errors.Is(err, executil.ErrTimeout) {
		return nil // dd cortado por el contexto: el parpadeo ya cumplió su función
	}
	if err != nil {
		return fmt.Errorf("identificar disco: %w", err)
	}
	return nil
}

// --- tareas del sistema (vía helper root confinado easyzfs-sysd) ---

// sysdHelper — única vía de escritura sobre /etc/cron* y /etc/systemd.
// EASYZFS_SYSD_HELPER permite sobreescribir la ruta (tests).
func sysdHelper() string {
	if h := os.Getenv("EASYZFS_SYSD_HELPER"); h != "" {
		return h
	}
	return "/usr/local/libexec/easyzfs-sysd"
}

// sysdRoot — prefijo de las rutas de /etc, el mismo EASYZFS_SYSD_ROOT que
// entiende el helper. Vacío en producción. Existe para que la comprobación de
// identidad y la escritura miren el MISMO árbol en los tests; si cada lado
// resolviera la ruta por su cuenta, el test no probaría nada.
func sysdRoot() string { return os.Getenv("EASYZFS_SYSD_ROOT") }

// El horario de cron ya no se valida con una clase de caracteres: lo hace
// model.ValidCronSchedule, que comprueba rangos y significado. La regex de antes
// daba por bueno "0 25 * * *", cron descartaba la entrada y la tarea dejaba de
// ejecutarse sin que nada lo dijera (#305).
var reTaskName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// verifyCronTarget — confirma que la línea que se va a reescribir sigue siendo
// la tarea que el usuario tenía delante.
//
// El objetivo llega validado contra la caché del colector (el cliente no puede
// inventárselo), pero la caché tiene hasta 5 minutos y el formulario los que
// haga falta. Sin esta comprobación, una línea insertada por encima en ese rato
// hace que el helper reescriba el horario de OTRO trabajo conservando su
// comando, devuelva 202 y deje en la auditoría el nombre del que el usuario
// quería. Se relee el fichero aquí, que es donde está el estado, en lugar de
// pasarle el dato al helper: su línea de órdenes es un contrato entre dos
// artefactos que se versionan por separado y no se actualizan juntos (#290).
//
// Fail-closed a propósito: si el fichero no se puede leer no se puede afirmar
// que la línea sea la correcta, y esto es la antesala de una escritura en /etc
// como root.
func verifyCronTarget(task model.SysTimer) error {
	data, err := os.ReadFile(filepath.Join(sysdRoot(), task.Origin))
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrSysTaskStale, err)
	}
	lines := strings.Split(string(data), "\n")
	if task.Line < 1 || task.Line > len(lines) {
		return ErrSysTaskStale
	}
	// hasUser=true: la whitelist del helper son /etc/crontab y /etc/cron.d/*, y
	// ambos llevan campo de usuario.
	_, command, ok := model.ParseCronLine(lines[task.Line-1], true)
	if !ok || command != task.Command {
		return ErrSysTaskStale
	}
	return nil
}

// SysTaskSetSchedule — cambia la periodicidad de una tarea del sistema.
// Cron: schedule de 5 campos o @atajo. Systemd: OnCalendar (valida el helper
// con systemd-analyze). La identidad de la tarea la valida el handler contra
// la caché del colector, y verifyCronTarget contra el fichero.
func (s *Service) SysTaskSetSchedule(ctx context.Context, actor string, task model.SysTimer, schedule string) error {
	s.audit(ctx, actor, "systask.schedule", task.Name,
		map[string]any{"source": task.Source, "origin": task.Origin, "line": task.Line, "schedule": schedule}, true)
	if task.Source == "systemd" {
		if !strings.HasSuffix(task.Name, ".timer") {
			return ErrInvalidName
		}
		// El helper valida la sintaxis con systemd-analyze, pero el vacío
		// merece un error de la app: significa que el formulario se envió
		// sin horario, no que el usuario escribiera un OnCalendar raro.
		if strings.TrimSpace(schedule) == "" {
			return ErrInvalidInput
		}
		if _, err := executil.Run(ctx, 30*time.Second, sysdHelper(), "timer-set", task.Name, schedule); err != nil {
			return fmt.Errorf("cambiar timer: %w", err)
		}
		return nil
	}
	// El mensaje del validador viaja con el error: ante cinco campos, "entrada
	// inválida" a secas no le dice al administrador cuál está mal. actionErr lo
	// traduce a 400 porque ErrInvalidInput sigue envuelto.
	if err := model.ValidCronSchedule(schedule); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	if task.Line < 1 || !strings.HasPrefix(task.Origin, "/etc/") {
		return ErrInvalidInput
	}
	if err := verifyCronTarget(task); err != nil {
		return err
	}
	if _, err := executil.Run(ctx, 30*time.Second, sysdHelper(), "cron-set",
		task.Origin, strconv.Itoa(task.Line), schedule); err != nil {
		return fmt.Errorf("cambiar cron: %w", err)
	}
	return nil
}

// SysTaskMigrate — migra una entrada cron (fichero /etc) a systemd timer.
func (s *Service) SysTaskMigrate(ctx context.Context, actor string, task model.SysTimer, newName string) error {
	if task.Source != "cron" || task.Line < 1 || !strings.HasPrefix(task.Origin, "/etc/") {
		return ErrInvalidInput
	}
	if !reTaskName.MatchString(newName) {
		return ErrInvalidName
	}
	if err := verifyCronTarget(task); err != nil {
		return err
	}
	s.audit(ctx, actor, "systask.migrate", task.Name,
		map[string]any{"origin": task.Origin, "line": task.Line, "unit": "easyzfs-" + newName + ".timer"}, true)
	if _, err := executil.Run(ctx, 30*time.Second, sysdHelper(), "cron-to-timer",
		task.Origin, strconv.Itoa(task.Line), newName); err != nil {
		return fmt.Errorf("migrar a systemd: %w", err)
	}
	return nil
}

// Replace — 'zpool replace <pool> <old> <new>'; el resilver se observa en el colector.
// confirmed debe ser true solo si el handler validó {"confirm":pool}.
// newDev debería llegar ya resuelto a la ruta estable '/dev/disk/by-id/…'
// (lo hace el handler con el inventario de discos); se acepta también un
// nombre base como fallback cuando el disco no tiene enlace by-id.
func (s *Service) Replace(ctx context.Context, actor, pool, oldDev, newDev string, confirmed bool) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	if !reDev.MatchString(oldDev) || !validNewDev(newDev) {
		return ErrInvalidDev
	}
	s.audit(ctx, actor, "pool.replace", pool,
		map[string]any{"old_dev": oldDev, "new_dev": newDev}, confirmed)
	if _, err := executil.Run(ctx, 60*time.Second, "zpool", "replace",
		pool, oldDev, newDev); err != nil {
		return fmt.Errorf("replace: %w", err)
	}
	return nil
}

// reRaidzVdev — whitelist del objetivo de RAID-Z expansion ('raidz2-0').
var reRaidzVdev = regexp.MustCompile(`^raidz[123]-\d+$`)

// PoolExpand — 'zpool attach <pool> <vdev-raidz> <disco>' (RAID-Z expansion,
// OpenZFS ≥ 2.3). Añade UN disco a un vdev raidz existente; la relocalización
// de bloques se observa como scan 'expand' en el colector zpool.
// La pertenencia del vdev al pool y la disponibilidad del disco las valida el
// handler contra la caché de colectores (aquí solo whitelists + audit).
func (s *Service) PoolExpand(ctx context.Context, actor, pool, vdev, disk string, confirmed bool) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	if !reRaidzVdev.MatchString(vdev) {
		return fmt.Errorf("%w: el vdev objetivo debe ser raidz[123]-N", ErrInvalidInput)
	}
	if !validNewDev(disk) { // nombre base o /dev/disk/by-id/… (#470)
		return ErrInvalidDev
	}
	s.audit(ctx, actor, "pool.expand", pool,
		map[string]any{"vdev": vdev, "disk": disk}, confirmed)
	if _, err := executil.Run(ctx, 60*time.Second, "zpool", "attach", pool, vdev, disk); err != nil {
		return fmt.Errorf("expandir raidz: %w", err)
	}
	return nil
}

// vdevArgs traduce topología + lista de discos a argumentos de zpool.
// stripe: discos sueltos; mirror/raidzN: palabra clave + discos.
// Cada disco se valida con validNewDev: nombre base ('sda', 'ata-XXX') o ruta
// estable '/dev/disk/by-id/...' (preferida, issue #107).
func vdevArgs(topo string, disks []string) ([]string, error) {
	if len(disks) == 0 {
		return nil, fmt.Errorf("%w: se requiere al menos 1 disco", ErrInvalidDev)
	}
	args := []string{}
	if topo != "stripe" {
		// mirror|raidz1|raidz2|raidz3 son palabras clave válidas de zpool
		args = append(args, topo)
	}
	for _, d := range disks {
		if !validNewDev(d) {
			return nil, ErrInvalidDev
		}
		args = append(args, d)
	}
	return args, nil
}

// --- Datasets ---

// DatasetCreate — 'zfs create [-p] [-o compression=..] [-o atime=..] [-o quota=..]
// [-V size] [-o encryption=aes-256-gcm -o keyformat=passphrase -o keylocation=prompt] <pool/name>'.
// Con encrypted=true la passphrase va SOLO por stdin (nunca argv/logs/audit) y
// el buffer se limpia antes de volver.
// atime: "" (no tocar, hereda del pool) | "on" | "off" | "relatime" (recomendado).
func (s *Service) DatasetCreate(ctx context.Context, actor, pool, name, typ, compression string,
	quota, volsize uint64, encrypted bool, passphrase, atime string, sharing bool) error {
	if !rePool.MatchString(pool) || !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	full := pool + "/" + name
	if !reDataset.MatchString(full) {
		return ErrInvalidName
	}
	if compression != "lz4" && compression != "zstd" && compression != "off" {
		return fmt.Errorf("compresión inválida (lz4|zstd|off)")
	}
	if atime != "" && atime != "on" && atime != "off" && atime != "relatime" {
		return fmt.Errorf("%w: atime debe ser on, off o relatime", ErrInvalidInput)
	}
	args := []string{"create", "-p", "-o", "compression=" + compression}
	switch atime {
	case "relatime":
		// relatime es una propiedad aparte en ZFS, no un valor de atime:
		// atime=on explícito por si el padre lo tiene desactivado.
		args = append(args, "-o", "atime=on", "-o", "relatime=on")
	case "on":
		// atime completo: anula un relatime heredado del padre.
		args = append(args, "-o", "atime=on", "-o", "relatime=off")
	case "off":
		args = append(args, "-o", "atime=off")
	}
	// acltype=posixacl + xattr=sa: datasets para compartir (Samba, NFS, Time
	// Machine en contenedor). Con el acltype=off por defecto, un ACL POSIX
	// falla con Operation not supported y la app que comparte acaba en
	// chmod 777 (issue #166).
	if sharing {
		args = append(args, "-o", "acltype=posixacl", "-o", "xattr=sa")
	}
	if quota > 0 {
		args = append(args, "-o", "quota="+strconv.FormatUint(quota, 10))
	}
	if typ == "volume" {
		if volsize == 0 {
			return fmt.Errorf("volsize_bytes requerido para type=volume")
		}
		args = append(args, "-V", strconv.FormatUint(volsize, 10))
	} else if typ != "fs" {
		return fmt.Errorf("type inválido (fs|volume)")
	}
	var keyBuf []byte
	if encrypted {
		if len(passphrase) < 8 {
			return fmt.Errorf("%w: la passphrase debe tener al menos 8 caracteres", ErrInvalidInput)
		}
		args = append(args, "-o", "encryption=aes-256-gcm",
			"-o", "keyformat=passphrase", "-o", "keylocation=prompt")
		// zfs pide la passphrase DOS veces por prompt (verificación).
		keyBuf = []byte(passphrase + "\n" + passphrase + "\n")
		defer executil.Zero(keyBuf)
	}
	args = append(args, full)
	s.audit(ctx, actor, "dataset.create", full, map[string]any{
		"type": typ, "compression": compression, "atime": atime, "sharing": sharing,
		"quota_bytes": quota, "volsize_bytes": volsize, "encrypted": encrypted, // NUNCA la passphrase
	}, false)
	var err error
	if encrypted {
		_, err = executil.RunStdin(ctx, 30*time.Second, keyBuf, "zfs", args...)
	} else {
		_, err = executil.Run(ctx, 30*time.Second, "zfs", args...)
	}
	if err != nil {
		return fmt.Errorf("crear dataset: %w", err)
	}
	return nil
}

// DatasetLoadKey — 'zfs load-key <name>' con la passphrase por stdin
// (sin -n: carga la clave y monta). Desbloquea datasets cifrados.
func (s *Service) DatasetLoadKey(ctx context.Context, actor, name, passphrase string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	if passphrase == "" {
		return fmt.Errorf("%w: passphrase requerida", ErrInvalidInput)
	}
	s.audit(ctx, actor, "dataset.unlock", name, nil, false) // SIN la clave
	keyBuf := []byte(passphrase + "\n")
	defer executil.Zero(keyBuf)
	if _, err := executil.RunStdin(ctx, 30*time.Second, keyBuf, "zfs", "load-key", name); err != nil {
		return fmt.Errorf("desbloquear dataset: %w", err)
	}
	return nil
}

// DatasetUnloadKey — 'zfs unload-key <name>': desmonta y retira la clave.
// Si el dataset está ocupado zfs falla y se devuelve el error legible
// (NO se fuerza con -f: sería un desmontaje destructivo de ficheros abiertos).
func (s *Service) DatasetUnloadKey(ctx context.Context, actor, name string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.lock", name, nil, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "unload-key", name); err != nil {
		return fmt.Errorf("bloquear dataset: %w", err)
	}
	return nil
}

// DatasetChangeKey — 'zfs change-key -o keyformat=passphrase <name>' con la
// NUEVA passphrase por stdin (zfs la pide dos veces).
//
// Con la clave cargada zfs no pide la actual, así que antes se comprueba aquí
// (#417): hasta entonces cualquier texto no vacío valía. 'zfs load-key -n' es
// un dry-run que solo verifica la clave, también con ella ya cargada; '-L
// prompt' la lee de stdin aunque keylocation apunte a un fichero. Va contra la
// encryptionroot: sobre un hijo que hereda la clave, load-key falla.
func (s *Service) DatasetChangeKey(ctx context.Context, actor, name, currentPassphrase, newPassphrase string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	if currentPassphrase == "" {
		return fmt.Errorf("%w: se requiere la passphrase actual", ErrInvalidInput)
	}
	if len(newPassphrase) < 8 {
		return fmt.Errorf("%w: la passphrase nueva debe tener al menos 8 caracteres", ErrInvalidInput)
	}
	root := name
	if out, err := executil.Run(ctx, 15*time.Second, "zfs", "get", "-H", "-o", "value", "encryptionroot", name); err != nil {
		return fmt.Errorf("cambiar clave: %w", err)
	} else if r := strings.TrimSpace(string(out)); r != "" && r != "-" {
		if !reDataset.MatchString(r) {
			return fmt.Errorf("cambiar clave: encryptionroot inesperada %q", r)
		}
		root = r
	}
	curBuf := []byte(currentPassphrase + "\n")
	defer executil.Zero(curBuf)
	if _, err := executil.RunStdin(ctx, 30*time.Second, curBuf, "zfs", "load-key", "-n", "-L", "prompt", root); err != nil {
		if strings.Contains(err.Error(), "ncorrect key") {
			return ErrWrongKey
		}
		return fmt.Errorf("comprobar la passphrase actual: %w", err)
	}
	s.audit(ctx, actor, "dataset.change_key", name, nil, false) // SIN claves
	keyBuf := []byte(newPassphrase + "\n" + newPassphrase + "\n")
	defer executil.Zero(keyBuf)
	if _, err := executil.RunStdin(ctx, 30*time.Second, keyBuf, "zfs",
		"change-key", "-o", "keyformat=passphrase", name); err != nil {
		return fmt.Errorf("cambiar clave: %w", err)
	}
	return nil
}

// DatasetPatch — 'zfs set quota=.. compression=.. <name>'.
func (s *Service) DatasetPatch(ctx context.Context, actor, name string,
	quota *uint64, compression *string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	props := []string{}
	if quota != nil {
		props = append(props, "quota="+strconv.FormatUint(*quota, 10))
	}
	if compression != nil {
		if *compression != "lz4" && *compression != "zstd" && *compression != "off" {
			return fmt.Errorf("compresión inválida (lz4|zstd|off)")
		}
		props = append(props, "compression="+*compression)
	}
	if len(props) == 0 {
		return nil
	}
	s.audit(ctx, actor, "dataset.patch", name, map[string]any{"props": props}, false)
	for _, p := range props {
		if _, err := executil.Run(ctx, 15*time.Second, "zfs", "set", p, name); err != nil {
			return fmt.Errorf("set %s: %w", p, err)
		}
	}
	return nil
}

// DatasetDelete — 'zfs destroy [-r] <name>' (destructiva: confirm obligatorio fuera).
func (s *Service) DatasetDelete(ctx context.Context, actor, name string, recursive bool) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.delete", name,
		map[string]any{"recursive": recursive}, true)
	args := []string{"destroy"}
	if recursive {
		args = append(args, "-r")
	}
	args = append(args, name)
	if _, err := executil.Run(ctx, 60*time.Second, "zfs", args...); err != nil {
		return fmt.Errorf("borrar dataset: %w", err)
	}
	return nil
}

// --- Snapshots ---

// SnapshotCreate — 'zfs snapshot [-r] <dataset>@<name>'.
func (s *Service) SnapshotCreate(ctx context.Context, actor, dataset, name string, recursive bool) error {
	if !reDataset.MatchString(dataset) || !reSnapName.MatchString(name) {
		return ErrInvalidName
	}
	full := dataset + "@" + name
	args := []string{"snapshot"}
	if recursive {
		args = append(args, "-r")
	}
	args = append(args, full)
	s.audit(ctx, actor, "snapshot.create", full, map[string]any{"recursive": recursive}, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", args...); err != nil {
		return fmt.Errorf("crear snapshot: %w", err)
	}
	return nil
}

// SnapshotDelete — 'zfs destroy <dataset>@<snap>' (destructiva).
func (s *Service) SnapshotDelete(ctx context.Context, actor, full string) error {
	ds, snap, ok := strings.Cut(full, "@")
	if !ok || !reDataset.MatchString(ds) || !reSnapName.MatchString(snap) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "snapshot.delete", full, nil, true)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "destroy", full); err != nil {
		if strings.Contains(err.Error(), "could not find any snapshots to destroy") {
			return ErrSnapshotNotFound
		}
		return fmt.Errorf("borrar snapshot: %w", err)
	}
	return nil
}

// SnapshotRollback — 'zfs rollback -r <dataset>@<snap>' (destructiva).
func (s *Service) SnapshotRollback(ctx context.Context, actor, full string) error {
	ds, snap, ok := strings.Cut(full, "@")
	if !ok || !reDataset.MatchString(ds) || !reSnapName.MatchString(snap) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "snapshot.rollback", full, nil, true)
	if _, err := executil.Run(ctx, 60*time.Second, "zfs", "rollback", "-r", full); err != nil {
		if strings.Contains(err.Error(), "dataset does not exist") {
			return ErrSnapshotNotFound
		}
		return fmt.Errorf("rollback: %w", err)
	}
	return nil
}

// SnapshotPrune — borra snapshots automáticos del dataset más viejos que cutoff.
// Devuelve cuántos se han borrado. Usado por el scheduler (retención).
//
// jobID (#395): solo se borra lo que creó ese job y lo anterior a #395, que no
// dice de quién es. Antes cualquier job podaba los snapshots de todos los del
// mismo árbol, y mandaba la retención más corta.
//
// jobCreated: un snapshot con el id del job pero anterior a él lo dejó otro
// job que tuvo antes ese id (los ids se reutilizaban, y siguen pudiendo
// coincidir al reinstalar con una base nueva o al importar una copia antigua).
// No es suyo: no se toca.
func (s *Service) SnapshotPrune(ctx context.Context, actor, dataset string, jobID int64, jobCreated, cutoff time.Time) (int, error) {
	out, err := executil.Run(ctx, 15*time.Second, "zfs", "list", "-Hp", "-r",
		"-t", "snapshot", "-o", "name,creation", dataset)
	if err != nil {
		return 0, err
	}
	deleted := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			continue
		}
		ds, snap, ok := strings.Cut(f[0], "@")
		// El scheduler crea con -r: podar el dataset y todo su árbol.
		inTree := ds == dataset || strings.HasPrefix(ds, dataset+"/")
		if !ok || !inTree {
			continue
		}
		owner, auto := model.AutoSnapOwner(snap)
		if !auto || (owner != 0 && owner != jobID) {
			continue
		}
		// Fail-closed: esto es la antesala de un `zfs destroy`, así que una
		// fecha que no se puede leer NO vale como "es antiquísimo". Con el
		// error ignorado, epoch se quedaba en 0 (1970) y el snapshot caía
		// siempre; un epoch tan grande que desborda ParseInt (una fecha en el
		// futuro) también se borraba.
		epoch, perr := strconv.ParseInt(f[1], 10, 64)
		if perr != nil {
			log.Printf("prune %s: fecha de creación ilegible (%q), no se toca", f[0], f[1])
			continue
		}
		created := time.Unix(epoch, 0)
		if created.After(cutoff) {
			continue
		}
		if owner != 0 && (jobCreated.IsZero() || created.Before(jobCreated)) {
			continue
		}
		if _, err := executil.Run(ctx, 30*time.Second, "zfs", "destroy", f[0]); err != nil {
			log.Printf("prune %s: %v", f[0], err)
			continue
		}
		deleted++
	}
	if deleted > 0 {
		s.audit(ctx, actor, "snapshot.prune", dataset,
			map[string]any{"deleted": deleted, "cutoff": cutoff.Format(time.RFC3339)}, false)
	}
	return deleted, nil
}

// DiffMaxEntries - tope de cambios que devuelve SnapshotDiff (#375).
const DiffMaxEntries = 10000

// SnapshotDiff — 'zfs diff -FHt <older> <newer>': lista los cambios entre
// dos snapshots de un mismo dataset. Lectura pura (sin audit ni confirm).
// Lee la salida línea a línea y para en DiffMaxEntries (truncated=true),
// cortando el proceso: con millones de ficheros cambiados, la salida entera,
// las entradas y el JSON llegaban a estar en memoria a la vez (#375).
func (s *Service) SnapshotDiff(ctx context.Context, older, newer string) (entries []DiffEntry, truncated bool, err error) {
	oldDS, oldSnap, ok := strings.Cut(older, "@")
	if !ok || !reDataset.MatchString(oldDS) || !reSnapName.MatchString(oldSnap) {
		return nil, false, ErrInvalidName
	}
	newDS, newSnap, ok := strings.Cut(newer, "@")
	if !ok || !reDataset.MatchString(newDS) || !reSnapName.MatchString(newSnap) {
		return nil, false, ErrInvalidName
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := executil.NewCommand(cctx, "zfs", "diff", "-FHt", older, newer)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, fmt.Errorf("diff entre snapshots: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, false, fmt.Errorf("diff entre snapshots: %w", err)
	}
	entries, truncated, readErr := readDiff(stdout, DiffMaxEntries)
	if truncated || readErr != nil {
		// El resto de la salida no se va a leer: sin cortar el proceso, zfs
		// se queda bloqueado escribiendo en la pipe y Wait espera al timeout.
		cancel()
	}
	werr := cmd.Wait()
	if truncated {
		return entries, true, nil
	}
	if readErr != nil {
		return nil, false, fmt.Errorf("diff entre snapshots: %w", readErr)
	}
	if cctx.Err() == context.DeadlineExceeded {
		return nil, false, fmt.Errorf("diff entre snapshots: zfs: %w tras 30s", executil.ErrTimeout)
	}
	if werr != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			if len(msg) > 200 {
				msg = msg[:200] + "..."
			}
			return nil, false, fmt.Errorf("diff entre snapshots: zfs: %s", msg)
		}
		return nil, false, fmt.Errorf("diff entre snapshots: zfs: %w", werr)
	}
	return entries, false, nil
}

// readDiff - lee la salida de 'zfs diff -FHt' por líneas hasta max entradas.
// truncated indica que quedaba al menos una más sin leer.
func readDiff(r io.Reader, max int) (entries []DiffEntry, truncated bool, err error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20) // dos rutas de hasta 4 KiB escapadas caben de sobra
	for sc.Scan() {
		e, ok := parseDiffLine(sc.Text())
		if !ok {
			continue
		}
		if len(entries) == max {
			return entries, true, nil
		}
		entries = append(entries, e)
	}
	return entries, false, sc.Err()
}

// parseDiffLines — columnas de 'zfs diff -FHt'. Separado de la ejecución para
// poder probarlo sin un ZFS delante, que es lo que faltaba para que el error
// de índices de #279 se viera.
//
// El orden lo fijan print_file() y print_rename() de lib/libzfs/libzfs_diff.c,
// y cada opción añade su columna:
//
//	-t  ts        "%10lld.%09lld\t"
//	    cambio    "%c\t"            M, +, -, R
//	-F  tipo      "%c\t"            F, /, @, |, =, B, C, >, P, ?
//	    ruta      print_cmn()
//
//	ts \t cambio \t tipo \t ruta [\t ruta_nueva]
//
// O sea CUATRO columnas mínimo. Leer la ruta de f[2] devuelve el carácter del
// tipo de fichero, no una ruta, que es lo que el endpoint venía publicando.
//
// Dos formas más sobre la misma salida:
//   - print_link_change() añade "\t(%+d)" detrás de la ruta cuando cambia el
//     número de enlaces duros, así que una línea M puede traer 5 campos sin
//     ser un rename: el tipo de cambio manda, no el número de campos.
//   - print_rename() con -H separa las dos rutas con un tabulador pelado. Es
//     seguro partir por tabuladores porque zfs escapa los caracteres de
//     control de las rutas salvo con -h (no_mangle), que no se le pasa.
func parseDiffLines(out string) []DiffEntry {
	entries, _, _ := readDiff(strings.NewReader(out), int(^uint(0)>>1))
	return entries
}

// parseDiffLine - una línea de 'zfs diff -FHt' (ver parseDiffLines).
func parseDiffLine(line string) (DiffEntry, bool) {
	f := strings.Split(line, "\t")
	if len(f) < 4 {
		return DiffEntry{}, false
	}
	e := DiffEntry{Type: f[1], FileType: f[2], Path: f[3]}
	if e.Type == "R" && len(f) > 4 {
		e.NewPath = f[4]
	}
	return e, true
}

// --- SMART ---

// SmartTest — 'smartctl -t short|long /dev/<dev>'; el resultado se observa en el colector.
func (s *Service) SmartTest(ctx context.Context, actor, dev, testType string) error {
	if !reDev.MatchString(dev) {
		return ErrInvalidDev
	}
	if testType != "short" && testType != "long" {
		return fmt.Errorf("type inválido (short|long)")
	}
	s.audit(ctx, actor, "disk.smart_test."+testType, dev, nil, false)
	out, err := executil.RunTolerant(ctx, 15*time.Second, "smartctl",
		"-t", testType, "/dev/"+dev)
	if err != nil {
		outStr := string(out)
		if strings.Contains(outStr, "Testing has begun") ||
			strings.Contains(outStr, "Self-test has begun") {
			return nil
		}
		if strings.Contains(outStr, smartBusyMarker) {
			return fmt.Errorf("smart test %s: %w", dev, ErrBusy)
		}
		if l := lastLine(outStr); l != "" {
			return fmt.Errorf("smart test %s: %w: %s", dev, err, l)
		}
		return fmt.Errorf("smart test: %w", err)
	}
	return nil
}

// --- Clone + promote ---

// SnapshotClone — 'zfs clone [-o mountpoint=..] <snapshot>@<snap> <target>'.
// No destructivo: el clone hereda los bloques del snapshot (copy-on-write)
// y comparte espacio hasta que diverge.
func (s *Service) SnapshotClone(ctx context.Context, actor, snapshotFull, target, mountpoint string) error {
	ds, snap, ok := strings.Cut(snapshotFull, "@")
	if !ok || !reDataset.MatchString(ds) || !reSnapName.MatchString(snap) {
		return ErrInvalidName
	}
	if !reDataset.MatchString(target) {
		return ErrInvalidName
	}
	args := []string{"clone"}
	if mountpoint != "" {
		args = append(args, "-o", "mountpoint="+mountpoint)
	}
	args = append(args, snapshotFull, target)
	s.audit(ctx, actor, "snapshot.clone", target,
		map[string]any{"snapshot": snapshotFull, "mountpoint": mountpoint}, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", args...); err != nil {
		return fmt.Errorf("clonar snapshot: %w", err)
	}
	return nil
}

// DatasetPromote — 'zfs promote <name>'. Invierte la relación de clonación:
// el dataset promocionado se convierte en el origen (padre) y el dataset que
// lo clonó pasa a ser su hijo. No destructivo, pero irreversible.
func (s *Service) DatasetPromote(ctx context.Context, actor, name string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.promote", name, nil, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "promote", name); err != nil {
		return fmt.Errorf("promocionar dataset: %w", err)
	}
	return nil
}

// DatasetRename — 'zfs rename <old> <new>'. Renombra un dataset y todos sus
// hijos. Irreversible pero no destructivo (no borra datos).
func (s *Service) DatasetRename(ctx context.Context, actor, oldName, newName string) error {
	if !reDataset.MatchString(oldName) || !reDataset.MatchString(newName) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.rename", oldName,
		map[string]any{"new": newName}, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "rename", oldName, newName); err != nil {
		return fmt.Errorf("renombrar dataset: %w", err)
	}
	return nil
}

// DatasetMount — 'zfs mount <name>'. Monta un dataset desmontado.
// Idempotente: si ya está montado, zfs no hace nada.
func (s *Service) DatasetMount(ctx context.Context, actor, name string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.mount", name, nil, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "mount", name); err != nil {
		return fmt.Errorf("montar dataset: %w", err)
	}
	return nil
}

// DatasetUnmount — 'zfs unmount <name>' (sin -f). Desmonta un dataset.
// Si está ocupado (ficheros abiertos), zfs falla y se devuelve su error
// legible (mismo criterio que unload-key: no forzar desmontaje destructivo).
func (s *Service) DatasetUnmount(ctx context.Context, actor, name string) error {
	if !reDataset.MatchString(name) {
		return ErrInvalidName
	}
	s.audit(ctx, actor, "dataset.unmount", name, nil, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "unmount", name); err != nil {
		return fmt.Errorf("desmontar dataset: %w", err)
	}
	return nil
}

// PoolClear — 'zpool clear <pool> [dev]'. Limpia errores de un pool o vdev.
// Idempotente: si no hay errores, zpool no falla.
func (s *Service) PoolClear(ctx context.Context, actor, pool, dev string) error {
	if !rePool.MatchString(pool) {
		return ErrInvalidName
	}
	args := []string{"clear", pool}
	if dev != "" {
		if !reDev.MatchString(dev) {
			return ErrInvalidDev
		}
		args = append(args, dev)
	}
	s.audit(ctx, actor, "pool.clear", pool,
		map[string]any{"dev": dev}, false)
	if _, err := executil.Run(ctx, 30*time.Second, "zpool", args...); err != nil {
		return fmt.Errorf("limpiar errores: %w", err)
	}
	return nil
}
