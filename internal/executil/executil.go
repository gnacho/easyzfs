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

// RunDirect ejecuta name sin anteponer sudo NUNCA (para comandos que no
// necesitan root aunque el proceso corra sin privilegios, p. ej.
// `systemctl list-timers` o `crontab -l` del propio usuario).
func RunDirect(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s: %w tras %s", name, ErrTimeout, timeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %s", name, trimErr(ee.Stderr))
		}
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}

// Run ejecuta name con args y devuelve stdout. Nunca interpolar en shell.
// Si el proceso no es root (o EASYZFS_SUDO=1), antepone `sudo -n`.
func Run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	orig := name // para mensajes de error legibles
	name, args = command(name, args)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s: %w tras %s", orig, ErrTimeout, timeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %s", orig, trimErr(ee.Stderr))
		}
		return nil, fmt.Errorf("%s: %w", orig, err)
	}
	return out, nil
}

// RunTolerant ejecuta como Run pero, si el comando sale con código != 0,
// devuelve IGUALMENTE el stdout capturado junto al error. Pensado para
// smartctl, que usa el exit status como bitfield de avisos del disco
// (p. ej. 192 = self-test log con errores) y aun así emite JSON válido:
// descartar la salida convertiría un disco ENFERMO en "sin datos", que es
// exactamente lo contrario de lo que debe hacer un monitor.
func RunTolerant(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	orig := name
	name, args = command(name, args)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s: %w tras %s", orig, ErrTimeout, timeout)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return out, err // stdout válido pese al exit != 0
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", orig, err)
	}
	return out, nil
}

// RunStdin ejecuta name con args pasando stdin al proceso (p. ej. la
// passphrase de 'zfs load-key'/'zfs create -o keyformat=passphrase': NUNCA
// por argv, que es visible en ps / audit logs). El buffer NO se copia; el
// llamador debe limpiarlo tras la llamada (Zero). Misma política sudo/timeout
// que Run.
func RunStdin(ctx context.Context, timeout time.Duration, stdin []byte, name string, args ...string) ([]byte, error) {
	orig := name
	name, args = command(name, args)
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	out, err := cmd.Output()
	if cctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%s: %w tras %s", orig, ErrTimeout, timeout)
	}
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("%s: %s", orig, trimErr(ee.Stderr))
		}
		return nil, fmt.Errorf("%s: %w", orig, err)
	}
	return out, nil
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
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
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
