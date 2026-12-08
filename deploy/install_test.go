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
		"confirm", "_prompt_out", "_read_line", "write_unit", "summary")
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
DRY_RUN=1
SUDO=()
OPT_ROOT_MODE=0
OPT_AUTO_UPDATE="${OPT_AUTO_UPDATE:-}"
OPT_YES="${OPT_YES:-0}"
USE_WHIPTAIL=0
APP="easyzfs"
GENERATED_ADMIN=""
OPT_DEMO=0
OPT_PORT="8080"
INSTALLED_RELEASE=""
C_RESET=""; C_BOLD=""; C_RED=""; C_GREEN=""; C_YELLOW=""; C_BLUE=""; C_CYAN=""; C_GRAY=""
` + funcs + `
# Sin terminal de control: los prompts van a stderr y la respuesta sale de stdin.
tty_ok() { return 1; }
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
	cmd := exec.Command("bash", pathScript, work, mode)
	// El PATH propio se añade al final: Go usa el último valor de cada clave.
	cmd.Env = append(os.Environ(),
		"OPT_AUTO_UPDATE="+h.autoUpdate,
		"OPT_YES="+yes,
		"FAKE_IS_ENABLED="+h.enabled,
		"PATH="+path,
	)
	cmd.Stdin = strings.NewReader(h.reply)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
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
		{"instalación nueva: pregunta y el usuario acepta",
			host{autoUpdate: "", systemctl: true, enabled: "not-found", reply: "s\n"}, "0", "1", "1"},
		{"instalación nueva: pregunta y el usuario rechaza",
			host{autoUpdate: "", systemctl: true, enabled: "not-found", reply: "n\n"}, "0", "0", "1"},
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
