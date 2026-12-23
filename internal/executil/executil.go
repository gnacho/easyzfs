// Package executil — ejecución defensiva de comandos del sistema.
// Reglas del skill: CommandContext con timeout, args separados (NUNCA shell),
// un comando que falla degrada la métrica, jamás tumba el proceso.
package executil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// ErrTimeout indica que el comando superó su timeout.
var ErrTimeout = errors.New("timeout ejecutando comando")

// useSudo decide si los comandos privilegiados (zpool, zfs, smartctl, lsblk, crontab)
// se ejecutan vía `sudo -n`:
//   - EASYZFS_SUDO=1/true/yes → siempre sudo; =0/false/no → nunca.
//   - Sin override (auto): sudo solo si el proceso NO corre como root (euid != 0).
//
// NoNewPrivileges=yes en systemd rompería sudo; el unit lo evita (ver deploy/).
var useSudo = detectSudo()

func detectSudo() bool {
	switch v := strings.ToLower(os.Getenv("EASYZFS_SUDO")); v {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	}
	return os.Geteuid() != 0
}

// SudoEnabled expone la decisión (para logs/tests).
func SudoEnabled() bool { return useSudo }

// SetSudoForTest fuerza la decisión de sudo (tests que lanzan procesos reales
// sin privilegios, p.ej. el runner longops con sleep/printf).
func SetSudoForTest(v bool) { useSudo = v }

// hostnsHelper — helper root que ejecuta zfs/zpool en el namespace de montaje
// del host (ver deploy/easyzfs-hostns e issue #166).
const hostnsHelper = "/usr/local/libexec/easyzfs-hostns"

// hostns decide si zfs/zpool pasan por el helper de namespace:
//   - EASYZFS_HOSTNS=1/true/yes → siempre; =0/false/no → nunca.
//   - Sin override: si el helper está instalado.
//
// No se compara /proc/self/ns/mnt con /proc/1/ns/mnt: dentro del sandbox el
// usuario del servicio no puede leer el namespace de PID 1, así que esa
// comparación daba falso siempre. El helper solo lo instala el instalador en
// hosts con systemd, y dentro del namespace del host es un no-op.
var hostns = detectHostNS()

func detectHostNS() bool {
	switch v := strings.ToLower(os.Getenv("EASYZFS_HOSTNS")); v {
	case "1", "true", "yes":
		return true
	case "0", "false", "no":
		return false
	}
	fi, err := os.Stat(hostnsHelper)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// HostNSEnabled expone la decisión (logs y tests).
func HostNSEnabled() bool { return hostns }

// SetHostNSForTest fuerza la decisión de namespace en tests.
func SetHostNSForTest(v bool) { hostns = v }

// command aplica la política de namespace y de privilegios: zfs/zpool pasan
// por el helper del host cuando hostns está activo, y todo comando privilegiado
// se lanza con `sudo -n` cuando el proceso no corre como root.
func command(name string, args []string) (string, []string) {
	if hostns && (name == "zfs" || name == "zpool") {
		args = append([]string{name}, args...)
		name = hostnsHelper
	}
	if useSudo {
		args = append([]string{"-n", name}, args...)
		name = "sudo"
	}
	return name, args
}

// waitDelay acota cuánto espera Wait a que se cierren los descriptores de
// stdout/stderr DESPUÉS de haber matado el grupo. Sin esta cota, un nieto que
// ignore el SIGKILL (zombi de un driver trabado) dejaría a Output() esperando
// un EOF que no llega nunca.
const waitDelay = 2 * time.Second

// timedCmd construye el comando de una llamada Run* con timeout.
//
// La parte importante es la cancelación. `exec.CommandContext` por defecto
// mata SOLO al proceso líder, y `cmd.Output()` no espera a que el proceso
// muera: espera a que la tubería de stdout llegue a EOF. En la instalación por
// defecto el líder es `sudo`, que NO hace exec sino fork+wait, así que el
// comando de verdad (zfs, zpool, smartctl…) es un NIETO que hereda esa tubería
// y la mantiene abierta. Resultado: el timeout caducaba, el error decía
// "timeout tras 5s" y la llamada seguía bloqueada el tiempo que durase el
// comando. Por eso el comando lidera su propio grupo y la cancelación va al
// grupo entero.
func timedCmd(cctx context.Context, name string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Env = cLocaleEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = groupCancel(cmd)
	cmd.WaitDelay = waitDelay
	return cmd
}

// killGrace — lo que espera KillGroup entre el SIGTERM y el SIGKILL de
// escalado. Menor que waitDelay, para que el escalado llegue antes de que Wait
// se rinda. Variable para los tests.
var killGrace = 1500 * time.Millisecond

// KillGroup termina el grupo de procesos que lidera pid: SIGTERM al grupo y,
// pasada killGrace, SIGKILL al grupo para lo que lo haya ignorado.
//
// Empezar por SIGKILL no sirve en la instalación por defecto (#419). El
// servicio corre como usuario sin privilegios y el grupo es `sudo` + el
// comando real, que corre como root. El kernel solo deja a un proceso sin
// privilegios señalizar a los de su mismo uid real o guardado, así que el
// SIGKILL mata a sudo y no llega al comando, que sigue vivo colgado de PID 1
// (medido en un host de producción con sudo 1.9.16p2). sudo sí reenvía al
// comando las señales que puede capturar, como SIGTERM.
//
// El SIGKILL de escalado tampoco alcanza al comando root, pero cubre a los
// procesos propios que ignoren SIGTERM. Va al pgid, que queda libre al morir
// el grupo: que el kernel lo reasigne a otro líder de grupo dentro de la
// gracia es teórico.
func KillGroup(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone // ya había muerto
		}
		return err
	}
	time.AfterFunc(killGrace, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	return nil
}

// groupCancel — cmd.Cancel que termina el grupo entero con KillGroup. El
// Cancel por defecto de exec.CommandContext mata con SIGKILL solo al líder,
// que en la instalación por defecto es sudo.
func groupCancel(cmd *exec.Cmd) func() error {
	return func() error {
		if cmd.Process == nil {
			return os.ErrProcessDone
		}
		return KillGroup(cmd.Process.Pid)
	}
}

// cLocaleEnv devuelve el entorno del proceso con LC_ALL=C, para que la salida
// que luego parseamos no dependa del idioma del host.
//
// El daemon hereda el locale del sistema (en citadel-01, LANG=en_US.UTF-8), y
// zpool llama a setlocale, así que `zpool status -j` emitía las fechas con
// formato de 12 horas ("Sun Dec 13 05:56:43 PM CET 2026") en vez del de 24
// (#252). Lo mismo valdría para cualquier idioma con coma decimal, que dejaría
// los tamaños de scan_stats sin parsear.
//
// LC_ALL gana a LANG y a cualquier LC_*, así que basta con añadirlo al final.
func cLocaleEnv() []string {
	return append(os.Environ(), "LC_ALL=C")
}

// runOpts — las tres cosas en las que se diferencian las variantes de Run.
type runOpts struct {
	elevate  bool   // anteponer sudo/hostns según la política de command()
	tolerant bool   // devolver stdout aunque el exit code sea != 0
	stdin    []byte // alimentar stdin (passphrases: nunca por argv)
}

// runWith es el cuerpo ÚNICO de RunDirect/Run/RunTolerant/RunStdin. Antes
// había cuatro copias del mismo bloque, y el fallo de #242 (el timeout no
// alcanzaba al nieto) estaba en las cuatro a la vez. Con un solo cuerpo,
// arreglarlo es arreglarlo una vez, y el próximo RunLoQueSea lo hereda.
func runWith(ctx context.Context, timeout time.Duration, o runOpts, name string, args []string) ([]byte, error) {
	orig := name // para mensajes de error legibles
	if o.elevate {
		name, args = command(name, args)
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := timedCmd(cctx, name, args)
	if o.stdin != nil {
		cmd.Stdin = bytes.NewReader(o.stdin)
	}
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s: %w tras %s", orig, ErrTimeout, timeout)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if o.tolerant {
			return out, err // stdout válido pese al exit != 0
		}
		if len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %s", orig, trimErr(ee.Stderr))
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", orig, err)
	}
	return out, nil
}

// RunDirect ejecuta name sin anteponer sudo NUNCA (para comandos que no
// necesitan root aunque el proceso corra sin privilegios, p. ej.
// `systemctl list-timers` o `crontab -l` del propio usuario).
func RunDirect(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runWith(ctx, timeout, runOpts{}, name, args)
}

// Run ejecuta name con args y devuelve stdout. Nunca interpolar en shell.
// Si el proceso no es root (o EASYZFS_SUDO=1), antepone `sudo -n`.
func Run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runWith(ctx, timeout, runOpts{elevate: true}, name, args)
}

// RunTolerant ejecuta como Run pero, si el comando sale con código != 0,
// devuelve IGUALMENTE el stdout capturado junto al error. Pensado para
// smartctl, que usa el exit status como bitfield de avisos del disco
// (p. ej. 192 = self-test log con errores) y aun así emite JSON válido:
// descartar la salida convertiría un disco ENFERMO en "sin datos", que es
// exactamente lo contrario de lo que debe hacer un monitor.
func RunTolerant(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	return runWith(ctx, timeout, runOpts{elevate: true, tolerant: true}, name, args)
}

// RunStdin ejecuta name con args pasando stdin al proceso (p. ej. la
// passphrase de 'zfs load-key'/'zfs create -o keyformat=passphrase': NUNCA
// por argv, que es visible en ps / audit logs). El buffer NO se copia; el
// llamador debe limpiarlo tras la llamada (Zero). Misma política sudo/timeout
// que Run.
func RunStdin(ctx context.Context, timeout time.Duration, stdin []byte, name string, args ...string) ([]byte, error) {
	if stdin == nil {
		stdin = []byte{} // no-nil: runWith distingue "sin stdin" de "stdin vacío"
	}
	return runWith(ctx, timeout, runOpts{elevate: true, stdin: stdin}, name, args)
}

// Zero sobrescribe un buffer sensible (passphrase) antes de soltarlo.
// runtime no expone utilidad de borrado; bucle manual que el compilador no
// elimina (escribe memoria viva referenciada tras la llamada).
func Zero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// NewCommand construye un *exec.Cmd sobre ctx aplicando la misma política de
// sudo que Run (sin timeout propio: lo gestiona el ctx del llamador). Pensado
// para procesos largos o persistentes (zpool events -f, zfs rewrite…) que no
// caben en el patrón Run+timeout.
func NewCommand(ctx context.Context, name string, args ...string) *exec.Cmd {
	name, args = command(name, args)
	return newCmd(ctx, name, args)
}

// NewCommandDirect construye el *exec.Cmd sin anteponer sudo NUNCA, el
// equivalente de RunDirect para procesos largos. Es lo que necesita un
// intérprete de shell que orquesta un pipeline: elevar el propio `bash` sería
// conceder root a secas, así que el privilegio va en los comandos de dentro
// (ver ShellPrefix) y el shell corre sin él.
func NewCommandDirect(ctx context.Context, name string, args ...string) *exec.Cmd {
	return newCmd(ctx, name, args)
}

func newCmd(ctx context.Context, name string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = cLocaleEnv() // mismo motivo que en timedCmd
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Al cancelar el contexto, el grupo entero (#419); sin esto el timeout de
	// 'zpool history' solo mataba a sudo y la lectura seguía hasta el final.
	cmd.Cancel = groupCancel(cmd)
	cmd.WaitDelay = waitDelay
	return cmd
}

// ShellPrefix devuelve lo que hay que anteponer a name DENTRO de un pipeline
// de shell para que reciba el mismo trato que le daría Run: `sudo -n ` cuando
// el proceso no corre como root, y el helper de namespace cuando aplica. El
// llamador lo concatena al comando:
//
//	executil.ShellPrefix("zfs") + "zfs send -v tank/a@s"
//
// Existe porque el shell que une el pipeline NO debe ir elevado (ver
// NewCommandDirect) y, aun así, cada comando de dentro sí lo necesita. La
// coherencia con command() la vigila TestShellPrefixMatchesCommandPolicy.
func ShellPrefix(name string) string {
	var p string
	if useSudo {
		p = "sudo -n "
	}
	if hostns && (name == "zfs" || name == "zpool") {
		p += hostnsHelper + " "
	}
	return p
}

// trimErr recorta stderr para mensajes de error legibles (máx. 200 chars).
func trimErr(b []byte) string {
	s := string(b)
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
