package deploy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ejecutaDeps lanza un trozo de install.sh con un PATH que SOLO contiene los
// stubs indicados, para que no cuente lo que tenga instalado la máquina del
// test. dpkg-query responde "instalado" para los paquetes de instalados; apt-get
// deja constancia de cada llamada en apt.log.
func ejecutaDeps(t *testing.T, comandos []string, instalados []string, llamada string) (salida, aptLog string) {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "deps_present", "install_dependencies", "deps_debian")

	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("sin bash")
	}
	stub := func(nombre, cuerpo string) {
		if err := os.WriteFile(filepath.Join(bin, nombre), []byte("#!"+bash+"\n"+cuerpo), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range comandos {
		stub(c, "exit 0\n")
	}
	aptLog = filepath.Join(dir, "apt.log")
	stub("apt-get", `printf '%s\n' "$*" >> "$APT_LOG"`+"\n")
	stub("env", `while [ "${1#*=}" != "$1" ]; do shift; done; exec "$@"`+"\n")
	stub("grep", `[ "$1" = "-q" ] && { read -r l || true; [ "$l" = "$2" ]; exit; }; exit 2`+"\n")
	stub("dpkg-query", `for p in $INSTALADOS; do [ "$p" = "${!#}" ] && { printf 'install ok installed'; exit 0; }; done; exit 1`+"\n")

	script := `set -euo pipefail
SUDO=()
DRY_RUN=0
DISTRO_FAMILY=debian
step() { :; }
info() { printf 'INFO: %s\n' "$*"; }
ok() { printf 'OK: %s\n' "$*"; }
die() { echo "DIE: $*"; exit 1; }
run() { "$@"; }
verify_zfs_stack() { echo VERIFY; }
zfs_already_in_kernel() { return 0; }
` + funcs + llamada + "\n"
	cmd := exec.Command(bash, "-c", script)
	cmd.Env = []string{"PATH=" + bin, "APT_LOG=" + aptLog, "INSTALADOS=" + strings.Join(instalados, " ")}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("falló: %v\n%s", err, out.String())
	}
	b, _ := os.ReadFile(aptLog)
	return out.String(), string(b)
}

var todosLosPaquetes = []string{"zfsutils-linux", "smartmontools", "util-linux", "curl", "ca-certificates"}

// Reinstalación: las herramientas ya están, así que no se llama a apt-get. Si
// se le llamaba, actualizaba zfsutils-linux por su cuenta (#511).
func TestConLasHerramientasPresentesNoSeTocaApt(t *testing.T) {
	salida, apt := ejecutaDeps(t, []string{"zpool", "zfs", "smartctl", "lsblk", "curl"}, todosLosPaquetes, "install_dependencies")
	if apt != "" {
		t.Fatalf("se llamó a apt-get:\n%s", apt)
	}
	if !strings.Contains(salida, "VERIFY") {
		t.Fatalf("no se verificó la pila ZFS:\n%s", salida)
	}
}

// Falta smartctl: se pasa a apt, pero solo con el paquete que falta y con
// --no-upgrade.
func TestSoloSeInstalaLoQueFalta(t *testing.T) {
	instalados := []string{"zfsutils-linux", "util-linux", "curl", "ca-certificates"}
	_, apt := ejecutaDeps(t, []string{"zpool", "zfs", "lsblk", "curl"}, instalados, "install_dependencies")
	var install string
	for _, l := range strings.Split(strings.TrimSpace(apt), "\n") {
		if strings.HasPrefix(l, "install") {
			install = l
		}
	}
	if install != "install -y --no-upgrade smartmontools" {
		t.Fatalf("apt-get install = %q, esperaba solo smartmontools con --no-upgrade\n%s", install, apt)
	}
}

// Todos los paquetes instalados aunque deps_present no lo vea (p. ej. un
// usuario sin /usr/sbin en el PATH): deps_debian tampoco llama a apt-get.
func TestDebianConTodoInstaladoNoLlamaAApt(t *testing.T) {
	_, apt := ejecutaDeps(t, nil, todosLosPaquetes, "deps_debian")
	if apt != "" {
		t.Fatalf("se llamó a apt-get:\n%s", apt)
	}
}
