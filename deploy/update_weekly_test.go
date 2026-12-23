// update_weekly_test.go — qué hace el auto-update semanal después de descargar.
//
// Lo que no puede volver a pasar: instalaba el binario por su cuenta y se
// saltaba todo lo que viene después (#316). La copia para volver atrás iba a
// ${INSTALL_BIN}.bak-<fecha>, que no lee nadie, mientras el rollback miraba
// <upd_dir>/easyzfs.prev; los helpers empotrados no se sincronizaban; y las
// copias se acumulaban sin que nada las podara. Ahora delega en
// easyzfs-apply.sh, que es quien ya hacía bien ese trabajo.
//
// El arnés ejecuta el script ENTERO con curl, systemctl y logger de mentira, y
// un easyzfs-apply.sh falso que apunta con qué argumentos se le llamó.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// contenidoBinario — lo que "descarga" el curl falso. El checksums.txt que
// sirve lleva su sha256 de verdad, calculado sobre estos mismos bytes, para que
// la verificación del script sea la real y no una simulada.
const contenidoBinario = "BINARIO-NUEVO-9.9.9"

const curlRelease = `#!/bin/sh
dest=""
url=""
prev=""
for a in "$@"; do
  case "$prev" in -o) dest="$a" ;; esac
  case "$a" in https://*) url="$a" ;; esac
  prev="$a"
done
case "$url" in
  *api.github.com*releases/latest*)
    printf '%s\n' '{ "tag_name": "v9.9.9", "prerelease": false }'
    ;;
  *checksums.txt)
    if [ "${SHA_MALO:-0}" = "1" ]; then
      sha="0000000000000000000000000000000000000000000000000000000000000000"
    else
      sha=$(printf '%s' "${CONTENIDO:?}" | sha256sum | cut -d' ' -f1)
    fi
    printf '%s  easyzfs_linux_amd64\n' "$sha" > "${dest:?}"
    ;;
  *easyzfs_linux_*)
    printf '%s' "${CONTENIDO:?}" > "${dest:?}"
    ;;
  *) echo "curl falso: URL inesperada: $url" >&2; exit 22 ;;
esac
exit 0
`

// systemctl falso: sirve la unidad de apply (de donde el script saca las rutas
// cuando no se las pasan) y deja constancia de lo que se le pide.
const systemctlFalso = `#!/bin/sh
printf '%s\n' "$*" >> "${SYSTEMCTL_LOG:?}"
if [ "${1:-}" = "cat" ]; then
  [ -n "${UNIT_EXECSTART:-}" ] || exit 1
  printf '# /etc/systemd/system/easyzfs-update.service\n[Service]\nType=oneshot\n%s\n' "$UNIT_EXECSTART"
fi
exit 0
`

// apply falso: registra sus argumentos y, si se le pide, falla.
const applyFalso = `#!/bin/sh
printf '%s\n' "$*" >> "${APPLY_LOG:?}"
[ "${APPLY_FALLA:-0}" = "1" ] && exit 1
exit 0
`

type entornoWeekly struct {
	prefix     string // /opt/easyzfs de mentira
	updDir     string
	installBin string
	applyLog   string
	systemdLog string
	salida     string
	code       int
}

type opcionesWeekly struct {
	conApply     bool     // existe easyzfs-apply.sh
	applyFalla   bool     // y sale con error
	shaMalo      bool     // checksums.txt con un hash que no cuadra
	rollback     bool     // hay un .rollback-me pendiente
	marcador     string   // contenido de .release-id (vacío: no existe)
	execStart    string   // línea ExecStart de la unidad de apply
	argumentos   []string // los que recibe el script
	sinSystemctl bool     // systemctl no responde a 'cat'
}

func ejecutaWeekly(t *testing.T, o opcionesWeekly) entornoWeekly {
	t.Helper()
	dir := t.TempDir()
	e := entornoWeekly{
		prefix:     filepath.Join(dir, "opt"),
		updDir:     filepath.Join(dir, "var", "update"),
		installBin: filepath.Join(dir, "bin-instalado", "easyzfs"),
		applyLog:   filepath.Join(dir, "apply.log"),
		systemdLog: filepath.Join(dir, "systemctl.log"),
	}
	binDir := filepath.Join(dir, "stubs")
	for _, d := range []string{e.prefix, e.updDir, binDir, filepath.Dir(e.installBin)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// El binario "instalado" que estaría en marcha.
	if err := os.WriteFile(e.installBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"curl":      curlRelease,
		"systemctl": systemctlFalso,
		"logger":    "#!/bin/sh\nexit 0\n",
	}
	for n, cuerpo := range stubs {
		if err := os.WriteFile(filepath.Join(binDir, n), []byte(cuerpo), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if o.conApply {
		if err := os.WriteFile(filepath.Join(e.prefix, "easyzfs-apply.sh"), []byte(applyFalso), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if o.marcador != "" {
		if err := os.WriteFile(filepath.Join(e.prefix, ".release-id"), []byte(o.marcador+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if o.rollback {
		if err := os.WriteFile(filepath.Join(e.updDir, ".rollback-me"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	script, err := filepath.Abs("easyzfs-update-weekly.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", append([]string{script}, o.argumentos...)...)
	cmd.Dir = dir
	execStart := o.execStart
	if execStart == "" && !o.sinSystemctl {
		execStart = "ExecStart=/opt/easyzfs/easyzfs-apply.sh " + e.updDir + " " + e.installBin
	}
	env := append(os.Environ(),
		// PATH con los stubs delante: sha256sum, install, mkdir y uname siguen
		// siendo los de verdad, que es lo que hace real la verificación.
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"EASYZFS_WEEKLY_PREFIX="+e.prefix,
		"CONTENIDO="+contenidoBinario,
		"APPLY_LOG="+e.applyLog,
		"SYSTEMCTL_LOG="+e.systemdLog,
		"UNIT_EXECSTART="+execStart,
	)
	if o.applyFalla {
		env = append(env, "APPLY_FALLA=1")
	}
	if o.shaMalo {
		env = append(env, "SHA_MALO=1")
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	e.salida = string(out)
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			e.code = ee.ExitCode()
		} else {
			t.Fatalf("no se pudo ejecutar el script: %v", err)
		}
	}
	return e
}

func (e entornoWeekly) leeLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

// El caso normal: el binario verificado se deja donde el apply lo espera y es el
// apply quien lo instala, con el par de rutas de ESTE host.
func TestElSemanalDelegaLaInstalacionEnApply(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{
		conApply:   true,
		argumentos: nil, // sin argumentos: las rutas salen de la unidad
	})
	if e.code != 0 {
		t.Fatalf("salió con %d; salida:\n%s", e.code, e.salida)
	}
	llamada := strings.TrimSpace(e.leeLog(t, e.applyLog))
	if llamada == "" {
		t.Fatal("no se llamó a easyzfs-apply.sh: el semanal volvió a instalar por su cuenta")
	}
	quiero := e.updDir + " " + e.installBin
	if llamada != quiero {
		t.Errorf("a apply se le llamó con %q, esperaba %q", llamada, quiero)
	}
	// Y lo que le deja es el binario descargado, no otra cosa.
	nuevo, err := os.ReadFile(filepath.Join(e.updDir, "easyzfs.new"))
	if err != nil {
		t.Fatalf("no quedó easyzfs.new en el directorio de actualización: %v", err)
	}
	if string(nuevo) != contenidoBinario {
		t.Errorf("easyzfs.new tiene %q, esperaba el binario descargado", string(nuevo))
	}
	// El binario instalado NO lo toca el semanal: eso es cosa del apply.
	inst, _ := os.ReadFile(e.installBin)
	if string(inst) == contenidoBinario {
		t.Error("el semanal instaló el binario él mismo, saltándose la copia de seguridad y los helpers")
	}
	// Y la marca de versión queda puesta para no repetir la semana que viene.
	marca, err := os.ReadFile(filepath.Join(e.prefix, ".release-id"))
	if err != nil || strings.TrimSpace(string(marca)) != "9.9.9" {
		t.Errorf("marcador = %q / %v, esperaba 9.9.9", string(marca), err)
	}
}

// Y no vuelve a dejar una copia que nadie lee junto al binario instalado: eran
// 10 ficheros y 128 MB en cuatro meses, sin nadie que los podara.
func TestElSemanalNoDejaCopiasJuntoAlBinarioInstalado(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true})
	if e.code != 0 {
		t.Fatalf("salió con %d; salida:\n%s", e.code, e.salida)
	}
	sueltas, err := filepath.Glob(e.installBin + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(sueltas) > 0 {
		t.Errorf("dejó %d copia(s) donde no las lee nadie: %v", len(sueltas), sueltas)
	}
}

// Si el apply falla, el marcador NO se escribe: con él puesto, la comprobación
// de la semana siguiente daría la versión por instalada y no se reintentaría
// nunca, dejando el host clavado en la versión vieja sin decir nada.
func TestSiElApplyFallaNoSeMarcaLaVersionComoInstalada(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, applyFalla: true})
	if e.code == 0 {
		t.Errorf("salió con 0 aunque el apply falló; salida:\n%s", e.salida)
	}
	if _, err := os.Stat(filepath.Join(e.prefix, ".release-id")); err == nil {
		t.Error("marcó la versión como instalada después de que el apply fallara")
	}
}

// Sin el apply no se actualiza: instalar a pelo es lo que dejaba al host sin
// rollback, y un binario que no arranque instalado a ciegas deja el servicio
// caído y sin interfaz desde la que arreglarlo.
func TestSinApplyNoSeInstalaNada(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: false})
	if e.code != 6 {
		t.Errorf("salió con %d, esperaba 6; salida:\n%s", e.code, e.salida)
	}
	if _, err := os.Stat(filepath.Join(e.updDir, "easyzfs.new")); err == nil {
		t.Error("dejó un binario preparado que nadie va a instalar")
	}
	inst, _ := os.ReadFile(e.installBin)
	if string(inst) == contenidoBinario {
		t.Error("instaló el binario sin apply, que es justo lo que no debe hacer")
	}
	if _, err := os.Stat(filepath.Join(e.prefix, ".release-id")); err == nil {
		t.Error("marcó como instalada una versión que no llegó a instalarse")
	}
}

// Un rollback pedido desde la interfaz gana: la actualización semanal se aparta
// en vez de instalar la versión nueva y comerse la bandera.
func TestUnRollbackPendienteDetieneLaActualizacionSemanal(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, rollback: true})
	if e.code != 0 {
		t.Errorf("salió con %d, esperaba 0 (apartarse no es un fallo); salida:\n%s", e.code, e.salida)
	}
	if l := e.leeLog(t, e.applyLog); l != "" {
		t.Errorf("llamó al apply con un rollback pendiente: %q", l)
	}
	if _, err := os.Stat(filepath.Join(e.updDir, "easyzfs.new")); err == nil {
		t.Error("preparó la versión nueva encima de un rollback pendiente")
	}
	if _, err := os.Stat(filepath.Join(e.updDir, ".rollback-me")); err != nil {
		t.Error("se comió la bandera de rollback")
	}
}

// Los argumentos mandan sobre la unidad: es como se le pasan las rutas en los
// hosts nuevos, donde install.sh ya las escribe en el ExecStart.
func TestLasRutasDeLosArgumentosGananSobreLaUnidad(t *testing.T) {
	dirOtro := t.TempDir()
	e := ejecutaWeekly(t, opcionesWeekly{
		conApply:   true,
		execStart:  "ExecStart=/opt/easyzfs/easyzfs-apply.sh /ruta/que/no/es /bin/tampoco",
		argumentos: []string{dirOtro, filepath.Join(dirOtro, "easyzfs")},
	})
	if e.code != 0 {
		t.Fatalf("salió con %d; salida:\n%s", e.code, e.salida)
	}
	llamada := strings.TrimSpace(e.leeLog(t, e.applyLog))
	quiero := dirOtro + " " + filepath.Join(dirOtro, "easyzfs")
	if llamada != quiero {
		t.Errorf("a apply se le llamó con %q, esperaba los argumentos %q", llamada, quiero)
	}
}

// Y si no hay ni argumentos ni unidad que leer (un host con la unidad vieja y
// systemctl que no sabe responder), quedan los valores por defecto, que son los
// que install.sh ha usado siempre.
func TestSinArgumentosNiUnidadSeUsanLasRutasPorDefecto(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, sinSystemctl: true})
	// Las rutas por defecto son del sistema y en un test no se puede escribir
	// ahí, así que valen dos desenlaces y solo dos: o el apply recibió esas
	// rutas (el test corre como root), o el script murió intentando usarlas y
	// lo dice. Cualquier otra cosa significa que no las resolvió.
	const porDefecto = "/var/lib/easyzfs/update /usr/local/bin/easyzfs"
	llamada := strings.TrimSpace(e.leeLog(t, e.applyLog))
	switch {
	case llamada == porDefecto:
		// Resueltas y usadas.
	case llamada == "" && strings.Contains(e.salida, "/var/lib/easyzfs"):
		// No pudo crear el directorio del sistema, pero el que intentó es el
		// bueno: la resolución es lo que se mide aquí. (mkdir -p nombra el
		// primer componente que no puede crear, así que el mensaje dice
		// /var/lib/easyzfs y no .../update.)
	default:
		t.Errorf("no resolvió las rutas por defecto.\napply recibió: %q\nsalida:\n%s", llamada, e.salida)
	}
	// Y nunca le pasa rutas vacías, que es con lo que el apply aborta diciendo
	// que le falta un argumento.
	if strings.Contains(e.salida, "falta el directorio") || strings.Contains(e.salida, "falta la ruta") {
		t.Errorf("el apply se quedó sin rutas; salida:\n%s", e.salida)
	}
}

// La verificación sigue siendo la que para una descarga mala, y ahora importa
// más: lo que se prepara va al directorio del que el apply instala.
func TestUnChecksumQueNoCuadraNoLlegaAlApply(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, shaMalo: true})
	if e.code != 5 {
		t.Errorf("salió con %d, esperaba 5; salida:\n%s", e.code, e.salida)
	}
	if l := e.leeLog(t, e.applyLog); l != "" {
		t.Errorf("llamó al apply con un binario que no cuadra con su checksum: %q", l)
	}
	if _, err := os.Stat(filepath.Join(e.updDir, "easyzfs.new")); err == nil {
		t.Error("dejó en el directorio de actualización un binario sin verificar")
	}
}

// Con la versión ya instalada no se descarga ni se toca nada.
func TestConLaVersionAlDiaNoSeHaceNada(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, marcador: "9.9.9"})
	if e.code != 0 {
		t.Errorf("salió con %d; salida:\n%s", e.code, e.salida)
	}
	if l := e.leeLog(t, e.applyLog); l != "" {
		t.Errorf("reinstaló una versión que ya estaba: %q", l)
	}
	if strings.Contains(e.salida, "STEP:download") {
		t.Error("se descargó la release estando al día")
	}
}

// El script viaja dentro del binario como los demás helpers privilegiados. Era
// el único que no: el que se ejecuta solo, sin que nadie pulse nada, y por tanto
// el único cuyos arreglos no llegaban nunca a un host en marcha. Sin esto, este
// mismo arreglo solo llegaría reinstalando a mano.
func TestElScriptSemanalViajaDentroDelBinario(t *testing.T) {
	h, ok := ByName("easyzfs-update-weekly.sh")
	if !ok {
		t.Fatal("el catálogo de helpers empotrados no lleva easyzfs-update-weekly.sh")
	}
	if h.Path != "/opt/easyzfs/easyzfs-update-weekly.sh" {
		t.Errorf("ruta del catálogo = %q", h.Path)
	}
	disco, err := os.ReadFile("easyzfs-update-weekly.sh")
	if err != nil {
		t.Fatal(err)
	}
	if string(h.Data) != string(disco) {
		t.Error("lo empotrado y el fichero de deploy/ no son lo mismo")
	}
}

// Guardarraíl de texto: que no vuelva a aparecer en el script la copia junto al
// binario instalado ni una instalación directa saltándose el apply.
func TestElScriptSemanalNoInstalaPorSuCuenta(t *testing.T) {
	b, err := os.ReadFile("easyzfs-update-weekly.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, linea := range strings.Split(string(b), "\n") {
		l := strings.TrimSpace(linea)
		if strings.HasPrefix(l, "#") {
			continue
		}
		if strings.Contains(l, ".bak-") {
			t.Errorf("vuelve a dejar una copia que no lee nadie: %s", l)
		}
		if strings.HasPrefix(l, "install ") && strings.Contains(l, "$INSTALL_BIN") {
			t.Errorf("vuelve a instalar el binario por su cuenta: %s", l)
		}
		if strings.HasPrefix(l, "systemctl restart") {
			t.Errorf("vuelve a reiniciar por su cuenta en vez de dejárselo al apply: %s", l)
		}
	}
}
