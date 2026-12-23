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
    # Las dos arquitecturas, como el checksums.txt real: el script elige la
    # suya con uname -m y el release se compila también en arm64 (#504).
    printf '%s  easyzfs_linux_amd64\n%s  easyzfs_linux_arm64\n' "$sha" "$sha" > "${dest:?}"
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
# Failback (#434): instaló, la versión no arrancó y volvió atrás.
if [ "${APPLY_FAILBACK:-0}" = "1" ]; then printf 'version=9.9.9\nfrom=1.0.0\n' > "$1/.update-failed"; exit 1; fi
[ "${APPLY_FALLA:-0}" = "1" ] && exit 1
exit 0
`

type entornoWeekly struct {
	prefix     string // /opt/easyzfs de mentira
	updDir     string
	installBin string
	applyLog   string
	systemdLog string
	loggerLog  string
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
	apagado      bool     // desactivado desde la interfaz (#434)
	fallida      string   // versión en .update-failed (#434)
	failback     bool     // el apply vuelve atrás (#434)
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
		loggerLog:  filepath.Join(dir, "logger.log"),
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
		"logger":    "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"${LOGGER_LOG:?}\"\nexit 0\n",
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
	if o.apagado {
		if err := os.WriteFile(filepath.Join(e.updDir, ".auto-update-off"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if o.fallida != "" {
		if err := os.WriteFile(filepath.Join(e.updDir, ".update-failed"), []byte("version="+o.fallida+"\nfrom=1.0.0\n"), 0o644); err != nil {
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
		"LOGGER_LOG="+e.loggerLog,
		"UNIT_EXECSTART="+execStart,
	)
	if o.applyFalla {
		env = append(env, "APPLY_FALLA=1")
	}
	if o.shaMalo {
		env = append(env, "SHA_MALO=1")
	}
	if o.failback {
		env = append(env, "APPLY_FAILBACK=1")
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
	// En un test no se puede escribir en las rutas del sistema, así que lo que
	// se mide es lo que el script dice haber resuelto, no si llegó a usarlas.
	// (Antes esto miraba el mensaje de error de mkdir, y el mensaje cambia de un
	// sistema a otro: aquí nombra la ruta y en el runner del CI dice solo
	// "mkdir: Permission denied".)
	dicho := e.leeLog(t, e.loggerLog)
	for _, quiero := range []string{"/var/lib/easyzfs/update", "/usr/local/bin/easyzfs"} {
		if !strings.Contains(dicho, quiero) {
			t.Errorf("no resolvió %s.\nregistrado: %s\nsalida:\n%s", quiero, dicho, e.salida)
		}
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

// estado - lo que deja el script para la interfaz (#434).
func (e entornoWeekly) estado(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(e.updDir, "auto-update.status"))
	if err != nil {
		t.Fatalf("no hay auto-update.status: %v\nsalida:\n%s", err, e.salida)
	}
	kv := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(l, "="); ok {
			kv[k] = v
		}
	}
	if kv["at"] == "" {
		t.Errorf("estado sin fecha: %q", b)
	}
	return kv
}

// #434: desactivado desde la interfaz, no sale ni a la red.
func TestDesactivadoDesdeLaInterfazNoHaceNada(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, apagado: true})
	if e.code != 0 {
		t.Fatalf("salió con %d\n%s", e.code, e.salida)
	}
	if strings.Contains(e.salida, "STEP:detect") || e.leeLog(t, e.applyLog) != "" {
		t.Fatalf("desactivado y aun así comprobó o instaló\n%s", e.salida)
	}
	if r := e.estado(t)["result"]; r != "disabled" {
		t.Errorf("result = %q, want disabled", r)
	}
}

// #434: una versión que ya falló no se reintenta cada semana; otra sí.
func TestUnaVersionQueNoArrancoNoSeReintenta(t *testing.T) {
	e := ejecutaWeekly(t, opcionesWeekly{conApply: true, fallida: "9.9.9"})
	if e.code != 0 || e.leeLog(t, e.applyLog) != "" {
		t.Fatalf("reintentó la versión fallida (code %d)\n%s", e.code, e.salida)
	}
	if st := e.estado(t); st["result"] != "skipped" || st["version"] != "9.9.9" {
		t.Errorf("estado = %v", st)
	}
	e = ejecutaWeekly(t, opcionesWeekly{conApply: true, fallida: "9.9.8"})
	if e.code != 0 || e.leeLog(t, e.applyLog) == "" {
		t.Fatalf("una versión distinta de la fallida no se aplicó (code %d)\n%s", e.code, e.salida)
	}
}

// #434: el resultado de cada pasada queda para la interfaz.
func TestElSemanalDejaElResultado(t *testing.T) {
	casos := []struct {
		nombre string
		o      opcionesWeekly
		result string
		detail string
	}{
		{"actualizado", opcionesWeekly{conApply: true}, "updated", ""},
		{"al día", opcionesWeekly{conApply: true, marcador: "9.9.9"}, "uptodate", ""},
		{"sha", opcionesWeekly{conApply: true, shaMalo: true}, "error", "SHA256"},
		{"failback", opcionesWeekly{conApply: true, failback: true}, "failed", "no arrancó"},
		{"apply roto", opcionesWeekly{conApply: true, applyFalla: true}, "error", "no pudo instalar"},
		{"sin apply", opcionesWeekly{}, "error", "reinstala"},
	}
	for _, c := range casos {
		e := ejecutaWeekly(t, c.o)
		st := e.estado(t)
		if st["result"] != c.result || !strings.Contains(st["detail"], c.detail) {
			t.Errorf("%s: estado = %v, want result=%s detail~%q", c.nombre, st, c.result, c.detail)
		}
		if c.result != "updated" && c.result != "uptodate" && e.code == 0 {
			t.Errorf("%s: salió con 0", c.nombre)
		}
	}
}
