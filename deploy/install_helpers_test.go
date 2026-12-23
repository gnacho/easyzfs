// install_helpers_test.go — de dónde saca install.sh los helpers privilegiados.
// Hasta ahora, en toda instalación que no fuera desde un clon del repositorio,
// los bajaba de la rama main: el binario era el de la release y el helper el de
// main, que puede ir por delante o por detrás (#290). Ahora el binario ya
// instalado, que los lleva dentro, es la fuente preferente.
//
// El arnés ejecuta la función extraída FUERA del directorio del repositorio,
// que es justo lo que pasa con `curl … | bash`: sin esto, script_dir apunta a
// deploy/ y el fichero local tapa el caso que se quiere medir.
package deploy

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// curlFalso simula la descarga del repo público y deja constancia de que se
// recurrió a ella.
const curlFalso = `#!/usr/bin/env bash
dest=""
for i in $(seq 1 $#); do
  if [ "${!i}" = "-o" ]; then j=$((i+1)); dest="${!j}"; fi
done
printf '%s\n' "$*" >> "${CURL_LOG:?}"
[ -n "$dest" ] && printf '%s' 'DESCARGADO-DE-MAIN' > "$dest"
exit 0
`

type entornoDeploy struct {
	dir     string
	dest    string
	curlLog string
	salida  string
}

// ejecutaInstallDeployFile — install_deploy_file tal cual está en install.sh,
// con un binario de mentira en INSTALL_BIN que lleva (o no) el helper dentro.
// local: fichero junto al instalador, como en un clon del repositorio.
func ejecutaInstallDeployFile(t *testing.T, nombre, empotrado, local string) entornoDeploy {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "install_deploy_file")

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "curl"), []byte(curlFalso), 0o755); err != nil {
		t.Fatal(err)
	}

	// El "binario instalado": responde a -write-helper solo si lleva el helper.
	cuerpo := "#!/usr/bin/env bash\nexit 1\n"
	if empotrado != "" {
		cuerpo = "#!/usr/bin/env bash\ncase \"${1:-}:${2:-}\" in\n" +
			"  -write-helper:" + nombre + ") printf '%s' " + comillaSh(empotrado) + " ;;\n" +
			"  *) exit 1 ;;\nesac\n"
	}
	instalado := filepath.Join(dir, "easyzfs")
	if err := os.WriteFile(instalado, []byte(cuerpo), 0o755); err != nil {
		t.Fatal(err)
	}
	if local != "" {
		if err := os.WriteFile(filepath.Join(dir, nombre), []byte(local), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	e := entornoDeploy{
		dir:     dir,
		dest:    filepath.Join(dir, "destino"),
		curlLog: filepath.Join(dir, "curl.log"),
	}
	// run() ejecuta de verdad, que es lo que permite mirar el fichero instalado.
	script := `set -euo pipefail
SUDO=()
DRY_RUN=0
OPT_BINARY=""
INSTALL_BIN="` + instalado + `"
info() { printf 'INFO: %s\n' "$*"; }
die() { echo "DIE: $*" >&2; exit 1; }
run() { "$@"; }
` + funcs + `
install_deploy_file ` + nombre + ` "$DEST" 0755
`
	cmd := exec.Command("bash", "-c", script)
	// Fuera del repositorio: si no, script_dir es deploy/ y el fichero del
	// repo gana siempre, que es el caso que NO se quiere medir aquí.
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CURL_LOG="+e.curlLog,
		"DEST="+e.dest)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("install_deploy_file falló: %v\n%s", err, out.String())
	}
	e.salida = out.String()
	return e
}

func (e entornoDeploy) instalado(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(e.dest)
	if err != nil {
		t.Fatalf("no se instaló nada en el destino: %v\n%s", err, e.salida)
	}
	return string(data)
}

func (e entornoDeploy) descargo() bool {
	_, err := os.Stat(e.curlLog)
	return err == nil
}

// Lo que no puede volver a pasar: instalar la release 2.9.37 y quedarse con el
// easyzfs-sysd de main, que lleva cambios que ese binario no espera (o al revés,
// que es como estábamos: binario nuevo, helper de hace meses).
func TestInstalaHelperDelBinarioYNoDeMain(t *testing.T) {
	const empotrado = "#!/usr/bin/env bash\n# el de esta versión\n"
	e := ejecutaInstallDeployFile(t, "easyzfs-sysd", empotrado, "")

	if got := e.instalado(t); got != empotrado {
		t.Errorf("instaló %q, esperaba el helper empotrado", got)
	}
	if e.descargo() {
		log, _ := os.ReadFile(e.curlLog)
		t.Errorf("descargó el helper de main teniéndolo dentro del binario: %s", string(log))
	}
	st, err := os.Stat(e.dest)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o755 {
		t.Errorf("el helper quedó con modo %04o, esperaba 0755", got)
	}
}

// Un binario anterior a los helpers empotrados no conoce la opción: entonces sí
// se descarga, que es lo único que queda. No puede morir en el intento.
func TestInstalaHelperDeMainSiElBinarioNoLoLleva(t *testing.T) {
	e := ejecutaInstallDeployFile(t, "easyzfs-sysd", "", "")

	if !e.descargo() {
		t.Error("no descargó el helper pese a que el binario no lo lleva dentro")
	}
	if got := e.instalado(t); got != "DESCARGADO-DE-MAIN" {
		t.Errorf("instaló %q, esperaba lo descargado", got)
	}
}

// Trabajando desde un clon, manda el fichero del repositorio: es lo que se está
// desarrollando, y tiene que poder probarse sin pasar por una release.
func TestElFicheroLocalGanaAlBinario(t *testing.T) {
	const local = "#!/usr/bin/env bash\n# el del clon, a medio escribir\n"
	e := ejecutaInstallDeployFile(t, "easyzfs-sysd", "#!/usr/bin/env bash\n# empotrado\n", local)

	if got := e.instalado(t); got != local {
		t.Errorf("instaló %q, esperaba el fichero del clon", got)
	}
	if e.descargo() {
		t.Error("descargó algo teniendo el fichero local")
	}
}

// Y lo que install.sh instala sin llevarlo empotrado (el script del timer
// semanal) sigue descargándose como siempre: -write-helper falla para ese
// nombre y la función no se queda atascada ahí.
func TestHelperNoEmpotradoSigueDescargandose(t *testing.T) {
	// El binario lleva otro helper, pero no este.
	e := ejecutaInstallDeployFile(t, "easyzfs-update-weekly.sh", "", "")

	if !e.descargo() {
		t.Error("no descargó un fichero que no está empotrado")
	}
	if !strings.Contains(e.salida, "Descargando") {
		t.Errorf("no informó de la descarga:\n%s", e.salida)
	}
}
