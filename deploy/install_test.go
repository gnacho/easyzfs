// Package deploy comprueba la decisión del auto-update semanal del instalador
// (deploy/install.sh) sin root y sin tocar el host: extrae las funciones del
// script y las ejecuta en DRY-RUN con un systemctl falso en el PATH.
package deploy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// extractFuncs devuelve de install.sh las funciones indicadas, tal cual: las
// de una línea ("nombre() { ... }") enteras, y las de varias desde "nombre() {"
// hasta la llave de cierre en la primera columna.
func extractFuncs(t *testing.T, src string, names ...string) string {
	t.Helper()
	lines := strings.Split(src, "\n")
	var b strings.Builder
	for _, name := range names {
		// "nombre() {" con uno o más espacios antes de la llave.
		head := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `\(\) *\{`)
		start := -1
		for i, l := range lines {
			if head.MatchString(l) {
				start = i
				break
			}
		}
		if start == -1 {
			t.Fatalf("install.sh: no se encontró la función %s()", name)
		}
		if strings.HasSuffix(lines[start], "}") {
			b.WriteString(lines[start])
			b.WriteByte('\n')
			continue
		}
		for _, l := range lines[start:] {
			b.WriteString(l)
			b.WriteByte('\n')
			if l == "}" {
				break
			}
		}
	}
	return b.String()
}

const fakeSystemctl = `#!/usr/bin/env bash
case "$1" in
  is-enabled) printf '%s\n' "${FAKE_IS_ENABLED:-not-found}"; exit "${FAKE_IS_ENABLED_RC:-1}" ;;
  *) exit 0 ;;
esac
`

// fakeHostname emula un `hostname` sin la opción -I (uutils, Arch Linux).
const fakeHostname = `#!/usr/bin/env bash
echo "hostname: invalid option -- 'I'" >&2
exit 64
`

// fakeWhiptail registra los argumentos recibidos y devuelve un código fijo, para
// comprobar qué opciones pasa confirm() a whiptail sin depender de un terminal.
const fakeWhiptail = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "${WHIPTAIL_LOG:?WHIPTAIL_LOG no definida}"
exit "${FAKE_WHIPTAIL_EXIT:-0}"
`

// host simula el estado del host antes de que corra el instalador.
type host struct {
	prev       string // "" = instalación nueva, "bin" o "unit" = ya instalado
	autoUpdate string // valor de OPT_AUTO_UPDATE
	yes        bool   // --yes
	systemctl  bool   // systemctl (falso) presente en el PATH
	enabled    string // salida de systemctl is-enabled
	timerFile  bool   // fichero de la unit presente (solo se mira sin systemctl)
	reply      string // respuesta del usuario por stdin

	// hostnameBroken sustituye `hostname` por uno que falla con -I (#170) y
	// deja el resto del PATH del equipo, porque summary usa cat.
	hostnameBroken bool

	// envWrite ejecuta configure_env de verdad (sin DRY-RUN) escribiendo el
	// fichero de entorno en el directorio temporal. envExisting es el contenido
	// previo de ese fichero (vacío = instalación nueva).
	envWrite    bool
	envExisting string
	port        string // --port
	// sudo simula a un usuario sin root: el fichero de entorno solo es
	// accesible dentro de los comandos lanzados con sudo. "denied" = ni así.
	sudo string
}

// fakeSudo abre el fichero de entorno solo mientras corre el comando.
const fakeSudo = `#!/usr/bin/env bash
f="$FAKE_ENV_FILE"
if [ -e "$f" ] && [ "$FAKE_SUDO" != denied ]; then chmod 600 "$f"; fi
"$@"; rc=$?
if [ -e "$f" ]; then chmod 000 "$f"; fi
exit $rc
`

// fakeOpenSSL evita depender del openssl del equipo en los tests.
const fakeOpenSSL = `#!/usr/bin/env bash
case "$2" in
  -hex) printf '%064d\n' 0 ;;
  *) printf 'AAAAAAAAAAAAAAAAAAAAAAAA\n' ;;
esac
`

// fakeInstall sustituye a `install` (coreutils): copia stdin al destino.
// El arnés no debe depender del install del sistema ni de cómo trate /dev/stdin.
const fakeInstall = `#!/usr/bin/env bash
while [ $# -gt 0 ]; do
  case "$1" in
    -m|-o|-g) shift 2 ;;
    *) break ;;
  esac
done
cat > "$2"
`

// envFileSection devuelve lo que el instalador escribió en el fichero de entorno.
func envFileSection(t *testing.T, out string) string {
	t.Helper()
	const marker = "=== ENV FILE ===\n"
	i := strings.Index(out, marker)
	if i == -1 {
		t.Fatalf("el arnés no imprimió el fichero de entorno:\n%s", out)
	}
	return out[i+len(marker):]
}

func hasLine(text, line string) bool {
	for _, l := range strings.Split(text, "\n") {
		if l == line {
			return true
		}
	}
	return false
}

// runInstaller extrae las funciones de install.sh, las corre sobre el host
// simulado en DRY-RUN y devuelve stdout y stderr juntos.
func runInstaller(t *testing.T, mode string, h host) string {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src),
		"step", "info", "ok", "warn", "run", "write_root_file",
		"was_installed", "weekly_update_state", "want_weekly_update",
		"confirm", "_prompt_out", "_read_line", "write_unit", "summary",
		"die", "err", "configure_env", "random_password", "prompt_password",
		"integrated_mode", "listen_addr", "check_url", "env_value")
	// Las funciones reales se instalan con otro nombre para envolverlas sin
	// recursión: un envoltorio que llamase a `confirm` se llamaría a sí mismo.
	// Se cuentan los prompts mostrados (no las llamadas a `confirm`): con --yes
	// `confirm` devuelve el defecto sin preguntar al usuario.
	funcs = strings.Replace(funcs, "\nconfirm() {", "\nconfirm_impl() {", 1)
	funcs = strings.Replace(funcs, "\n_prompt_out() {", "\n_prompt_out_impl() {", 1)

	dir := t.TempDir()
	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(filepath.Join(work, "prev"), 0o755); err != nil {
		t.Fatal(err)
	}
	switch h.prev {
	case "bin", "unit":
		if err := os.WriteFile(filepath.Join(work, "prev", h.prev), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if h.timerFile {
		if err := os.WriteFile(filepath.Join(work, "weekly.timer"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if h.envExisting != "" {
		if err := os.WriteFile(filepath.Join(work, "env"), []byte(h.envExisting), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	binDir := filepath.Join(dir, "bin")
	emptyDir := filepath.Join(dir, "empty")
	for _, d := range []string{binDir, emptyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	path := emptyDir
	if h.systemctl {
		fake := filepath.Join(binDir, "systemctl")
		if err := os.WriteFile(fake, []byte(fakeSystemctl), 0o755); err != nil {
			t.Fatal(err)
		}
		path = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	}

	script := `set -euo pipefail
T="$1"
SVC_USER="easyzfs"
INSTALL_BIN="$T/prev/bin"
UNIT_PATH="$T/prev/unit"
SUDOERS_PATH="$T/sudoers"
ENV_FILE="$T/env"
DATA_DIR="$T/data"
WEEKLY_TIMER="easyzfs-update-weekly.timer"
WEEKLY_TIMER_FILE="$T/weekly.timer"
DRY_RUN="${DRY_RUN:-1}"
SUDO=()
OPT_ROOT_MODE=0
OPT_AUTO_UPDATE="${OPT_AUTO_UPDATE:-}"
OPT_YES="${OPT_YES:-0}"
USE_WHIPTAIL=0
APP="easyzfs"
GENERATED_ADMIN=""
OPT_DEMO=0
OPT_PORT="${FAKE_PORT:-8080}"
PORT_FROM_FLAG=0
if [ -n "${FAKE_PORT:-}" ]; then PORT_FROM_FLAG=1; fi
if [ -n "${FAKE_SUDO:-}" ]; then SUDO=(sudo); chmod 000 "$ENV_FILE"; fi
INSTALLED_RELEASE=""
C_RESET=""; C_BOLD=""; C_RED=""; C_GREEN=""; C_YELLOW=""; C_BLUE=""; C_CYAN=""; C_GRAY=""
` + funcs + `
# Sin terminal de control: los prompts van a stderr y la respuesta sale de stdin.
tty_ok() { return 1; }
# El puerto del ensayo se considera libre: el test no abre sockets.
port_in_use() { return 1; }
_prompt_out() { prompts=$((prompts + 1)); _prompt_out_impl "$@"; }
confirm() { confirm_impl "$@"; }
prompts=0
PREV_INSTALLED=0
if was_installed; then PREV_INSTALLED=1; fi
case "$2" in
  decide)
    want=0
    if want_weekly_update; then want=1; fi
    printf 'RESULT prev=%s want=%s prompts=%s\n' "$PREV_INSTALLED" "$want" "$prompts"
    ;;
  write_unit)
    write_unit
    ;;
  summary)
    summary
    ;;
  configure_env)
    configure_env
    echo "CHECK $(check_url)"
    echo "=== ENV FILE ==="
    "${SUDO[@]}" cat "$ENV_FILE"
    ;;
esac
`
	pathScript := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(pathScript, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	yes := "0"
	if h.yes {
		yes = "1"
	}
	if h.hostnameBroken {
		fake := filepath.Join(binDir, "hostname")
		if err := os.WriteFile(fake, []byte(fakeHostname), 0o755); err != nil {
			t.Fatal(err)
		}
		path = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	}
	dryRun := "1"
	if h.envWrite {
		for name, body := range map[string]string{"openssl": fakeOpenSSL, "install": fakeInstall, "sudo": fakeSudo} {
			if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		path = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
		dryRun = "0"
		yes = "1"
	}
	cmd := exec.Command("bash", pathScript, work, mode)
	// El PATH propio se añade al final: Go usa el último valor de cada clave.
	cmd.Env = append(os.Environ(),
		"OPT_AUTO_UPDATE="+h.autoUpdate,
		"OPT_YES="+yes,
		"FAKE_IS_ENABLED="+h.enabled,
		"DRY_RUN="+dryRun,
		"FAKE_PORT="+h.port,
		"FAKE_SUDO="+h.sudo,
		"FAKE_ENV_FILE="+filepath.Join(work, "env"),
		"PATH="+path,
	)
	cmd.Stdin = strings.NewReader(h.reply)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil && h.sudo != "denied" {
		t.Fatalf("bash %s: %v\n%s", mode, err, out.String())
	}
	return out.String()
}

func TestWeeklyAutoUpdateDecision(t *testing.T) {
	cases := []struct {
		name        string
		host        host
		wantPrev    string
		want        string
		wantPrompts string // preguntas mostradas al usuario
	}{
		// #434: ya no se pregunta. Activo por defecto, se desactiva en Ajustes.
		{"instalación nueva interactiva: activo sin preguntar",
			host{autoUpdate: "", systemctl: true, enabled: "not-found", reply: "n\n"}, "0", "1", "0"},
		{"instalación nueva con --no-auto-update: no se instala",
			host{autoUpdate: "0", systemctl: true, enabled: "not-found"}, "0", "0", "0"},
		{"instalación nueva con --yes: se activa sin preguntar",
			host{autoUpdate: "", yes: true, systemctl: true, enabled: "not-found"}, "0", "1", "0"},
		{"reinstalación con el timer activado: lo conserva sin preguntar",
			host{prev: "bin", autoUpdate: "", yes: true, systemctl: true, enabled: "enabled"}, "1", "1", "0"},
		{"reinstalación interactiva con el timer activado: tampoco pregunta",
			host{prev: "unit", autoUpdate: "", systemctl: true, enabled: "enabled", reply: "n\n"}, "1", "1", "0"},
		{"reinstalación con el timer desactivado: lo conserva sin preguntar",
			host{prev: "unit", autoUpdate: "", yes: true, systemctl: true, enabled: "disabled"}, "1", "0", "0"},
		{"reinstalación sin la unit del timer: lo deja desactivado",
			host{prev: "bin", autoUpdate: "", yes: true, systemctl: true, enabled: "not-found"}, "1", "0", "0"},
		{"reinstalación con el timer enmascarado: lo deja desactivado",
			host{prev: "unit", autoUpdate: "", yes: true, systemctl: true, enabled: "masked"}, "1", "0", "0"},
		{"--auto-update manda al reinstalar sobre un timer desactivado",
			host{prev: "bin", autoUpdate: "1", yes: true, systemctl: true, enabled: "disabled"}, "1", "1", "0"},
		{"--no-auto-update manda al reinstalar sobre un timer activado",
			host{prev: "unit", autoUpdate: "0", yes: true, systemctl: true, enabled: "enabled"}, "1", "0", "0"},
		{"sin systemctl: hay fichero de la unit",
			host{prev: "bin", autoUpdate: "", yes: true, timerFile: true}, "1", "1", "0"},
		{"sin systemctl: no hay fichero de la unit",
			host{prev: "bin", autoUpdate: "", yes: true, timerFile: false}, "1", "0", "0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := runInstaller(t, "decide", c.host)
			want := "RESULT prev=" + c.wantPrev + " want=" + c.want + " prompts=" + c.wantPrompts
			if !strings.Contains(out, want) {
				t.Errorf("salida = %q\nesperaba %q", out, want)
			}
		})
	}
}

func TestWriteUnitDryRunReportsWeeklyDecision(t *testing.T) {
	cases := []struct {
		name       string
		host       host
		wantLine   string
		notWantSub string
	}{
		{"reinstalación con el timer activado",
			host{prev: "bin", yes: true, systemctl: true, enabled: "enabled"},
			"[DRY-RUN] instalaría easyzfs-update-weekly.timer + .service + script (se conserva el estado actual)", ""},
		{"reinstalación con el timer desactivado",
			host{prev: "bin", yes: true, systemctl: true, enabled: "disabled"},
			"[DRY-RUN] no instalaría el auto-update semanal (se conserva el estado actual)", ""},
		{"instalación nueva con --yes",
			host{yes: true, systemctl: true, enabled: "not-found"},
			"[DRY-RUN] instalaría easyzfs-update-weekly.timer + .service + script (instalación nueva)", "no instalaría"},
		{"reinstalación con --no-auto-update",
			host{prev: "bin", autoUpdate: "0", yes: true, systemctl: true, enabled: "enabled"},
			"[DRY-RUN] no instalaría el auto-update semanal (--no-auto-update)", ""},
		{"reinstalación con --auto-update",
			host{prev: "bin", autoUpdate: "1", yes: true, systemctl: true, enabled: "disabled"},
			"[DRY-RUN] instalaría easyzfs-update-weekly.timer + .service + script (--auto-update)", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out := runInstaller(t, "write_unit", c.host)
			if !strings.Contains(out, c.wantLine) {
				t.Errorf("falta %q en la salida del DRY-RUN:\n%s", c.wantLine, out)
			}
			if c.notWantSub != "" && strings.Contains(out, c.notWantSub) {
				t.Errorf("no esperaba %q en la salida del DRY-RUN:\n%s", c.notWantSub, out)
			}
		})
	}
}

func TestSummarySurvivesHostnameFailure(t *testing.T) {
	out := runInstaller(t, "summary", host{hostnameBroken: true})
	for _, want := range []string{"Instalación completada", "URL:      http://127.0.0.1:8080"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en el resumen:\n%s", want, out)
		}
	}
}

// TestConfigureEnvKeepsEmbedOrigin (#172): el instalador reescribe el fichero
// de entorno y debe conservar el origen de embebido que ya hubiera en él. Una
// instalación nueva no lo añade.
func TestConfigureEnvKeepsEmbedOrigin(t *testing.T) {
	existing := "LISTEN_ADDR=:8080\n" +
		"SESSION_SECRET=keep-this-secret\n" +
		"ADMIN_PASSWORD=keep-this-password\n" +
		"EASYZFS_EMBED_ORIGIN=https://panel.example\n"
	env := envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true, envExisting: existing}))
	for _, want := range []string{
		"LISTEN_ADDR=:8080",
		"SESSION_SECRET=keep-this-secret",
		"ADMIN_PASSWORD=keep-this-password",
		"EASYZFS_EMBED_ORIGIN=https://panel.example",
	} {
		if !hasLine(env, want) {
			t.Errorf("falta la línea %q en el fichero de entorno reescrito:\n%s", want, env)
		}
	}

	env = envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true}))
	if strings.Contains(env, "EASYZFS_EMBED_ORIGIN") {
		t.Errorf("una instalación nueva no debe añadir el origen de embebido:\n%s", env)
	}
}

// TestConfigureEnvKeepsOptionalVars (#173): las variables opcionales que el
// instalador no gestiona (COOKIE_SECURE, EASYZFS_*, RETENTION_DAYS) se
// conservan al reinstalar. Las gestionadas siguen su regla (secretos y puerto
// reutilizados, DEMO solo con --demo) y no se duplican, y los comentarios del
// fichero anterior no se copian.
func TestConfigureEnvKeepsOptionalVars(t *testing.T) {
	existing := "# comentario del admin, no se copia\n" +
		"LISTEN_ADDR=:9999\n" +
		"SESSION_SECRET=old-secret\n" +
		"ADMIN_PASSWORD=old-password\n" +
		"DEMO=1\n" +
		"COOKIE_SECURE=1\n" +
		"RETENTION_DAYS=45\n" +
		"EASYZFS_MCP_ENABLED=1\n"
	env := envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true, envExisting: existing}))

	for _, want := range []string{
		"COOKIE_SECURE=1",
		"RETENTION_DAYS=45",
		"EASYZFS_MCP_ENABLED=1",
		"SESSION_SECRET=old-secret",
		"LISTEN_ADDR=:9999",
	} {
		if !hasLine(env, want) {
			t.Errorf("falta la línea %q en el fichero reescrito:\n%s", want, env)
		}
	}
	if strings.Contains(env, "# comentario") {
		t.Errorf("no debe copiar comentarios del fichero anterior:\n%s", env)
	}
	if hasLine(env, "DEMO=1") {
		t.Errorf("sin --demo no debe quedar DEMO=1:\n%s", env)
	}
	for _, key := range []string{"LISTEN_ADDR=", "SESSION_SECRET=", "COOKIE_SECURE=", "RETENTION_DAYS=", "EASYZFS_MCP_ENABLED="} {
		if n := strings.Count(env, key); n != 1 {
			t.Errorf("%s aparece %d veces, quiero 1:\n%s", key, n, env)
		}
	}
}

// Reinstalar con sudo desde un usuario normal conserva el fichero de entorno:
// es de root y 0600, y antes se daba por inexistente y se regeneraba.
func TestConfigureEnvConSudoConservaLoQueHay(t *testing.T) {
	existing := "LISTEN_ADDR=:9999\nSESSION_SECRET=old-secret\nADMIN_PASSWORD=old-password\n" +
		"WEBHOOK_SECRET=old-webhook\nVAPID_PRIVATE_KEY=old-vapid\nVAPID_PUBLIC_KEY=old-pub\nCOOKIE_SECURE=1\n"
	env := envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true, sudo: "ok", envExisting: existing}))
	for _, want := range strings.Split(strings.TrimSpace(existing), "\n") {
		if !hasLine(env, want) {
			t.Errorf("falta la línea %q:\n%s", want, env)
		}
	}
}

// Si existe y no se puede leer, el instalador para en vez de sobrescribirlo.
func TestConfigureEnvIlegibleNoSeSobrescribe(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root lee cualquier fichero")
	}
	out := runInstaller(t, "configure_env", host{envWrite: true, sudo: "denied", envExisting: "SESSION_SECRET=old-secret\n"})
	if !strings.Contains(out, "No se puede leer") || strings.Contains(out, "=== ENV FILE ===") {
		t.Errorf("debería abortar sin escribir:\n%s", out)
	}
}

// Reinstalar no cambia la interfaz en la que escucha el servicio; --port solo
// cambia el puerto.
func TestConfigureEnvConservaLaDireccionDeEscucha(t *testing.T) {
	for _, c := range []struct{ antes, port, want, check string }{
		{"127.0.0.1:9000", "", "127.0.0.1:9000", "127.0.0.1:9000"},
		{"127.0.0.1:9000", "9100", "127.0.0.1:9100", "127.0.0.1:9100"},
		{`"127.0.0.1:9000"`, "", "127.0.0.1:9000", "127.0.0.1:9000"},
		{"[::1]:9000", "", "[::1]:9000", "[::1]:9000"},
		{"192.0.2.5:9000", "", "192.0.2.5:9000", "192.0.2.5:9000"},
		{"0.0.0.0:9000", "", "0.0.0.0:9000", "127.0.0.1:9000"},
		{":9000", "9100", ":9100", "127.0.0.1:9100"},
	} {
		out := runInstaller(t, "configure_env", host{envWrite: true, port: c.port,
			envExisting: "LISTEN_ADDR=" + c.antes + "\nSESSION_SECRET=s\nADMIN_PASSWORD=p\n"})
		if env := envFileSection(t, out); !hasLine(env, "LISTEN_ADDR="+c.want) {
			t.Errorf("%s --port %q: esperaba LISTEN_ADDR=%s:\n%s", c.antes, c.port, c.want, env)
		}
		if !strings.Contains(out, "CHECK http://"+c.check+"/api/version") {
			t.Errorf("%s: la comprobación final debe ir a %s:\n%s", c.antes, c.check, out)
		}
	}
}

// runConfirmWhiptail ejecuta confirm() de install.sh con USE_WHIPTAIL=1 y un
// whiptail falso que registra sus argumentos en WHIPTAIL_LOG. Devuelve las
// líneas registradas (una por llamada).
func runConfirmWhiptail(t *testing.T, def string) string {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "confirm")

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "whiptail"), []byte(fakeWhiptail), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "whiptail.log")

	script := `set -euo pipefail
APP="easyzfs"
OPT_YES=0
USE_WHIPTAIL=1
_prompt_out() { :; }
_read_line() { :; }
` + funcs + `
confirm "pregunta" "$1"
`
	path := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	cmd := exec.Command("bash", "-c", script, "bash", def)
	cmd.Env = append(os.Environ(), "PATH="+path, "WHIPTAIL_LOG="+logPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("confirm(%s): %v\n%s", def, err, out.String())
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("whiptail no registró argumentos: %v", err)
	}
	return string(log)
}

// TestConfirmWhiptailDefault (#178): confirm() con whiptail debe forzar el
// defecto "no" con --defaultno y, para "sí", no pasar ningún flag (--yesno ya
// marca "sí" por defecto). `--defaultyes` no existe en whiptail y lo mataba.
func TestConfirmWhiptailDefault(t *testing.T) {
	yes := runConfirmWhiptail(t, "1")
	if strings.Contains(yes, "defaultyes") {
		t.Errorf("con defecto sí no debe usar --defaultyes:\n%s", yes)
	}
	if strings.Contains(yes, "defaultno") {
		t.Errorf("con defecto sí no debe usar --defaultno:\n%s", yes)
	}
	if !strings.Contains(yes, "--yesno") {
		t.Errorf("falta --yesno en la llamada a whiptail:\n%s", yes)
	}

	no := runConfirmWhiptail(t, "0")
	if strings.Contains(no, "defaultyes") {
		t.Errorf("con defecto no no debe usar --defaultyes:\n%s", no)
	}
	if !strings.Contains(no, "--defaultno") {
		t.Errorf("con defecto no falta --defaultno:\n%s", no)
	}
}

// runMenuWhiptail ejecuta menu() de install.sh con USE_WHIPTAIL=1, un
// whiptail falso que registra sus argumentos y un tput que dice que el
// terminal tiene cols columnas. Devuelve la línea registrada.
func runMenuWhiptail(t *testing.T, cols string, options ...string) string {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "menu")

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "whiptail"), []byte(fakeWhiptail), 0o755); err != nil {
		t.Fatal(err)
	}
	fakeTput := "#!/usr/bin/env bash\necho \"$FAKE_COLS\"\n"
	if err := os.WriteFile(filepath.Join(binDir, "tput"), []byte(fakeTput), 0o755); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "whiptail.log")

	script := `set -euo pipefail
USE_WHIPTAIL=1
_prompt_out() { :; }
_read_line() { :; }
` + funcs + `
menu choice "titulo" "texto" "$@"
`
	path := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	cmd := exec.Command("bash", append([]string{"-c", script, "bash"}, options...)...)
	cmd.Env = append(os.Environ(), "PATH="+path, "WHIPTAIL_LOG="+logPath, "FAKE_COLS="+cols)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("menu (cols=%s): %v\n%s", cols, err, out.String())
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("whiptail no registró argumentos: %v", err)
	}
	return string(log)
}

// TestMenuWhiptailWidthFitsOptions: el cuadro del menú se ensancha hasta la
// opción más larga, sin pasar del terminal y sin bajar de 72 columnas.
func TestMenuWhiptailWidthFitsOptions(t *testing.T) {
	long := strings.Repeat("x", 64) // 1 + 64 + 10 = 75 columnas
	cases := []struct {
		name, cols string
		options    []string
		width      string
	}{
		{"opciones cortas", "200", []string{"a", "corta", "b", "otra"}, "72"},
		{"opción larga en terminal ancho", "200", []string{"a", long}, "75"},
		{"opción larga en terminal justo", "78", []string{"a", long}, "74"},
		{"terminal estrecho", "60", []string{"a", long}, "72"},
		{"tput sin número", "", []string{"a", long}, "75"},
	}
	for _, c := range cases {
		got := runMenuWhiptail(t, c.cols, c.options...)
		if !strings.Contains(got, "--menu texto 17 "+c.width+" 7 ") {
			t.Errorf("%s: se esperaba ancho %s:\n%s", c.name, c.width, got)
		}
	}
}

// runDepsDebian ejecuta deps_debian() de install.sh con apt-get y zpool falsos.
// zpoolOK decide si el kernel de prueba ya trae ZFS. Devuelve lo que el
// instalador mandó ejecutar (una línea por llamada a run()).
func runDepsDebian(t *testing.T, zpoolOK bool) string {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "deps_debian", "zfs_already_in_kernel")

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// zpool: el kernel "sabe" de ZFS o no. modprobe nunca debe romper el paso.
	zpoolBody := "#!/usr/bin/env bash\nexit 1\n"
	if zpoolOK {
		zpoolBody = "#!/usr/bin/env bash\necho 'zfs-2.4.4-pve1'\nexit 0\n"
	}
	for name, body := range map[string]string{
		"zpool":    zpoolBody,
		"modprobe": "#!/usr/bin/env bash\nexit 0\n",
	} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(dir, "run.log")

	script := `set -euo pipefail
SUDO=()
info() { :; }
warn() { :; }
die() { echo "DIE: $*" >&2; exit 1; }
run() { echo "RUN: $*" >> "$RUN_LOG"; }
` + funcs + `
deps_debian
`
	path := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+path, "RUN_LOG="+logPath)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("deps_debian(zpoolOK=%v): %v\n%s", zpoolOK, err, out.String())
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("run() no registró nada: %v", err)
	}
	return string(log)
}

// TestDepsDebianSkipsHeadersWhenZFSIsInTheKernel (#185): si el kernel ya trae
// ZFS (Proxmox, o cualquier kernel con ZFS integrado), el instalador no debe
// pedir las cabeceras: en PVE 9 el paquete ni existe (el paso fallaba con un
// aviso alarmante) y donde resuelve deja ~105 MB por cada kernel nuevo. Cuando
// el kernel no sabe de ZFS, el paso de DKMS sigue intacto.
func TestDepsDebianSkipsHeadersWhenZFSIsInTheKernel(t *testing.T) {
	withZFS := runDepsDebian(t, true)
	if !strings.Contains(withZFS, "zfsutils-linux") {
		t.Errorf("debe seguir instalando los paquetes base:\n%s", withZFS)
	}
	if strings.Contains(withZFS, "linux-headers") {
		t.Errorf("con ZFS en el kernel no debe pedir cabeceras:\n%s", withZFS)
	}

	withoutZFS := runDepsDebian(t, false)
	if !strings.Contains(withoutZFS, "linux-headers-") {
		t.Errorf("sin ZFS en el kernel debe pedir cabeceras para DKMS:\n%s", withoutZFS)
	}
}

// TestConfigureEnvIntegrated (#188): en modo integrado el instalador escribe
// LISTEN_ADDR desde PROXMENUX_LISTEN y añade EASYZFS_BASE_PATH y
// EASYZFS_PLUGIN_SECRET. Al reinstalar (update con --yes) se reescriben, no se
// conservan como opcionales ni se duplican.
func TestConfigureEnvIntegrated(t *testing.T) {
	const secret = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("PROXMENUX_BASE_PATH", "/plugins/easyzfs/")
	t.Setenv("PROXMENUX_LISTEN", "127.0.0.1:8880")
	t.Setenv("PROXMENUX_PLUGIN_SECRET", secret)

	env := envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true}))
	for _, want := range []string{
		"LISTEN_ADDR=127.0.0.1:8880",
		"EASYZFS_BASE_PATH=/plugins/easyzfs/",
		"EASYZFS_PLUGIN_SECRET=" + secret,
	} {
		if !hasLine(env, want) {
			t.Errorf("falta la línea %q en el fichero de entorno:\n%s", want, env)
		}
	}

	// Reinstalación: las claves gestionadas se reescriben (no se conservan como
	// opcionales) y no se duplican.
	existing := "LISTEN_ADDR=127.0.0.1:9999\n" +
		"EASYZFS_BASE_PATH=/plugins/old/\n" +
		"EASYZFS_PLUGIN_SECRET=" + strings.Repeat("0", 64) + "\n"
	env = envFileSection(t, runInstaller(t, "configure_env", host{envWrite: true, envExisting: existing}))
	for _, want := range []string{
		"LISTEN_ADDR=127.0.0.1:8880",
		"EASYZFS_BASE_PATH=/plugins/easyzfs/",
		"EASYZFS_PLUGIN_SECRET=" + secret,
	} {
		if !hasLine(env, want) {
			t.Errorf("reinstalación: falta la línea %q:\n%s", want, env)
		}
	}
	if strings.Count(env, "EASYZFS_PLUGIN_SECRET=") != 1 {
		t.Errorf("EASYZFS_PLUGIN_SECRET duplicado:\n%s", env)
	}
	if strings.Count(env, "EASYZFS_BASE_PATH=") != 1 {
		t.Errorf("EASYZFS_BASE_PATH duplicado:\n%s", env)
	}
}

// TestSummaryIntegrated (#188): el resumen en modo integrado menciona el Monitor
// y la ruta base, no la URL http://ip:puerto de una instalación independiente.
func TestSummaryIntegrated(t *testing.T) {
	t.Setenv("PROXMENUX_BASE_PATH", "/plugins/easyzfs/")
	t.Setenv("PROXMENUX_LISTEN", "127.0.0.1:8880")
	out := runInstaller(t, "summary", host{hostnameBroken: true})
	for _, want := range []string{"Instalación completada", "Modo integrado (ProxMenux)", "/plugins/easyzfs/", "127.0.0.1:8880"} {
		if !strings.Contains(out, want) {
			t.Errorf("falta %q en el resumen:\n%s", want, out)
		}
	}
	if strings.Contains(out, "URL:      http://") {
		t.Errorf("el resumen integrado no debe mostrar URL http://ip:puerto:\n%s", out)
	}
}

// TestSetupDirsOwnsExistingData: con el usuario de servicio, setup_dirs pasa a
// ese usuario lo que ya había en el directorio de datos (app.db y backups/ de
// una instalación anterior como root); en modo root no cambia dueños.
func TestSetupDirsOwnsExistingData(t *testing.T) {
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "step", "ok", "run", "setup_dirs")
	for _, tc := range []struct {
		rootMode string
		chown    bool
	}{{"0", true}, {"1", false}} {
		script := funcs + `
DRY_RUN=1
SUDO=(sudo)
SVC_USER=easyzfs
DATA_DIR=/var/lib/easyzfs
ENV_DIR=/etc/easyzfs
OPT_ROOT_MODE=` + tc.rootMode + `
setup_dirs
`
		out, err := exec.Command("bash", "-c", script).CombinedOutput()
		if err != nil {
			t.Fatalf("setup_dirs (root=%s): %v\n%s", tc.rootMode, err, out)
		}
		has := strings.Contains(string(out), "chown -R easyzfs:easyzfs /var/lib/easyzfs")
		if has != tc.chown {
			t.Errorf("root=%s: chown -R del directorio de datos = %v, esperado %v\n%s",
				tc.rootMode, has, tc.chown, out)
		}
	}
}
