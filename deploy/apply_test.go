// Comprueba deploy/easyzfs-apply.sh, que es el único punto con privilegios del
// camino de actualización: copia el binario en marcha antes de pisarlo y se
// niega a instalar algo que no arranque. Se ejecuta de verdad, contra binarios
// falsos y un systemctl falso en el PATH, sin root y sin tocar el host (#229).
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSystemctl registra los reinicios en vez de tocar el host, y hace de
// servicio que arranca (#434): tras un restart, el binario instalado "escucha"
// y deja su versión en .alive, como hace la app real. Las versiones de
// EZ_BROKEN no llegan a escuchar y el servicio no queda activo.
const fakeSystemctlLog = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "${SYSTEMCTL_LOG:?}"
roto() { case " ${EZ_BROKEN:-} " in *" $1 "*) return 0 ;; esac; return 1; }
case "$1" in
  restart)
    v="$("${EZ_BIN:?}" -version 2>/dev/null)" || true
    roto "$v" || printf '%s\n' "$v" > "${EZ_UPD:?}/.alive"
    ;;
  is-active)
    v="$("${EZ_BIN:?}" -version 2>/dev/null)" || true
    roto "$v" && exit 3
    ;;
esac
exit 0
`

// applyEnv prepara un host de mentira: directorio de actualización, binario
// "instalado" y systemctl falso. Los binarios son scripts que responden a
// -version, que es justo lo que el script usa como prueba de vida.
type applyEnv struct {
	t       *testing.T
	dir     string
	updDir  string
	bin     string
	sysLog  string
	pathDir string
	broken  string // versiones que no arrancan, separadas por espacios (#434)
}

func newApplyEnv(t *testing.T, installedVersion string) *applyEnv {
	t.Helper()
	dir := t.TempDir()
	e := &applyEnv{
		t: t, dir: dir,
		updDir:  filepath.Join(dir, "update"),
		bin:     filepath.Join(dir, "easyzfs"),
		sysLog:  filepath.Join(dir, "systemctl.log"),
		pathDir: filepath.Join(dir, "bin"),
	}
	if err := os.MkdirAll(e.updDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.pathDir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.writeExe(e.bin, installedVersion)
	if err := os.WriteFile(filepath.Join(e.pathDir, "systemctl"), []byte(fakeSystemctlLog), 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

// writeExe escribe un "binario" que imprime su versión y sale 0.
func (e *applyEnv) writeExe(path, version string) {
	e.t.Helper()
	body := "#!/usr/bin/env bash\necho " + version + "\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *applyEnv) path(name string) string { return filepath.Join(e.updDir, name) }

func (e *applyEnv) touch(name string) {
	e.t.Helper()
	if err := os.WriteFile(e.path(name), []byte("x"), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// run ejecuta el script tal cual está en el repo.
func (e *applyEnv) run() (string, error) {
	e.t.Helper()
	cmd := exec.Command("./easyzfs-apply.sh", e.updDir, e.bin)
	cmd.Env = e.scriptEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// scriptEnv - entorno del script: systemctl falso delante en el PATH y
// esperas de arranque cortas para que un failback no tarde minutos.
func (e *applyEnv) scriptEnv() []string {
	return append(os.Environ(),
		"PATH="+e.pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SYSTEMCTL_LOG="+e.sysLog,
		"EZ_BIN="+e.bin, "EZ_UPD="+e.updDir, "EZ_BROKEN="+e.broken,
		"EASYZFS_APPLY_HEALTH_TIMEOUT=2", "EASYZFS_APPLY_HEALTH_SETTLE=0")
}

// installedVersion ejecuta el binario "instalado" y devuelve lo que dice ser.
func (e *applyEnv) installedVersion() string {
	e.t.Helper()
	out, err := exec.Command(e.bin, "-version").Output()
	if err != nil {
		return "«no arranca: " + err.Error() + "»"
	}
	return strings.TrimSpace(string(out))
}

func (e *applyEnv) exists(name string) bool {
	_, err := os.Stat(e.path(name))
	return err == nil
}

// Aplicar guarda el binario que estaba en marcha. Sin esta copia el rollback no
// tiene a qué volver, que era exactamente el estado anterior (#229).
func TestApplyBacksUpInstalledBinary(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	e.writeExe(e.path("easyzfs.new"), "2.9.38")
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if got := e.installedVersion(); got != "2.9.38" {
		t.Errorf("el binario instalado dice %q, esperaba 2.9.38\n%s", got, out)
	}
	if !e.exists("easyzfs.prev") {
		t.Fatalf("no se guardó copia del binario anterior\n%s", out)
	}
	ver, err := os.ReadFile(e.path("easyzfs.prev.version"))
	if err != nil {
		t.Fatalf("falta la versión de la copia: %v", err)
	}
	if strings.TrimSpace(string(ver)) != "2.9.37" {
		t.Errorf("la copia dice ser %q, esperaba 2.9.37", strings.TrimSpace(string(ver)))
	}
	if e.exists(".restart-me") {
		t.Error("la bandera sigue puesta: easyzfs-update.path volvería a dispararse")
	}
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no se reinició el servicio: %q", string(log))
	}
}

// Un fichero vacío es lo que deja el placeholder del primer apply: instalarlo
// deja el servicio muerto y sin interfaz desde la que arreglarlo.
func TestApplyRefusesEmptyBinary(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	if err := os.WriteFile(e.path("easyzfs.new"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	e.touch(".restart-me")

	out, err := e.run()
	if err == nil {
		t.Fatalf("debería abortar con un binario vacío:\n%s", out)
	}
	if got := e.installedVersion(); got != "2.9.37" {
		t.Errorf("el binario instalado cambió a %q", got)
	}
	if e.exists("easyzfs.prev") {
		t.Error("no debería haber copia: no se llegó a instalar nada")
	}
	if e.exists(".restart-me") {
		t.Error("la bandera sigue puesta: el intento entraría en bucle")
	}
}

// Un fichero con contenido pero que no ejecuta (truncado, otra arquitectura, no
// ELF) pasa cualquier comprobación de tamaño o de permisos.
func TestApplyRefusesBinaryThatDoesNotRun(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	if err := os.WriteFile(e.path("easyzfs.new"), []byte("\x7fELF basura truncada"), 0o755); err != nil {
		t.Fatal(err)
	}
	e.touch(".restart-me")

	out, err := e.run()
	if err == nil {
		t.Fatalf("debería abortar con un binario que no arranca:\n%s", out)
	}
	if got := e.installedVersion(); got != "2.9.37" {
		t.Errorf("el binario instalado cambió a %q", got)
	}
}

// Volver atrás instala la copia y la consume: dejarla anunciaría un rollback
// que ya no lleva a ninguna parte.
func TestRollbackInstallsPreviousAndConsumesIt(t *testing.T) {
	e := newApplyEnv(t, "2.9.38")
	e.writeExe(e.path("easyzfs.prev"), "2.9.37")
	if err := os.WriteFile(e.path("easyzfs.prev.version"), []byte("2.9.37\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.touch(".rollback-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("rollback: %v\n%s", err, out)
	}
	if got := e.installedVersion(); got != "2.9.37" {
		t.Errorf("el binario instalado dice %q, esperaba 2.9.37\n%s", got, out)
	}
	if e.exists("easyzfs.prev") || e.exists("easyzfs.prev.version") {
		t.Error("la copia debería consumirse al usarla")
	}
	if e.exists(".rollback-me") {
		t.Error("la bandera de rollback sigue puesta")
	}
}

// Sin copia, el rollback aborta sin tocar el binario en marcha.
func TestRollbackWithoutCopyAbortsCleanly(t *testing.T) {
	e := newApplyEnv(t, "2.9.38")
	e.touch(".rollback-me")

	out, err := e.run()
	if err == nil {
		t.Fatalf("debería abortar sin copia:\n%s", out)
	}
	if got := e.installedVersion(); got != "2.9.38" {
		t.Errorf("el binario instalado cambió a %q", got)
	}
	if log, _ := os.ReadFile(e.sysLog); strings.Contains(string(log), "restart") {
		t.Error("no debería reiniciar el servicio")
	}
}

// writeLegacyExe escribe un "binario" como los anteriores a la opción -version:
// se ejecuta bien, pero ante un flag desconocido Go sale con 2. Es exactamente
// lo que encuentra el PRIMER rollback de un host que venía de una versión vieja,
// así que si la prueba de vida exigiera un 0, ese rollback no existiría.
func (e *applyEnv) writeLegacyExe(path string) {
	e.t.Helper()
	body := "#!/usr/bin/env bash\nif [ \"$1\" = -version ]; then echo 'flag provided but not defined: -version' >&2; exit 2; fi\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

// La copia de un binario sin -version se guarda igual, sin fichero de versión:
// la interfaz prefiere no decir nada antes que inventar un número.
func TestApplyBacksUpLegacyBinaryWithoutVersion(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	e.writeLegacyExe(e.bin)
	e.writeExe(e.path("easyzfs.new"), "2.9.38")
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if !e.exists("easyzfs.prev") {
		t.Fatalf("no se guardó copia del binario anterior\n%s", out)
	}
	if e.exists("easyzfs.prev.version") {
		t.Error("no debería haber fichero de versión: el binario anterior no sabe decirla")
	}
}

// Y se puede volver a ella: rechazarla por no responder a -version dejaría sin
// rollback justo al host que viene de una versión antigua.
func TestRollbackToBinaryWithoutVersionFlag(t *testing.T) {
	e := newApplyEnv(t, "2.9.38")
	e.writeLegacyExe(e.path("easyzfs.prev"))
	e.touch(".rollback-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("rollback a un binario sin -version: %v\n%s", err, out)
	}
	// El binario instalado es ahora el antiguo: sale con 2 ante -version, no 0.
	if err := exec.Command(e.bin, "-version").Run(); err == nil {
		t.Errorf("sigue instalado el binario nuevo (responde a -version)\n%s", out)
	}
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no se reinició el servicio: %q", string(log))
	}
	if e.exists("easyzfs.prev") {
		t.Error("la copia debería consumirse al usarla")
	}
}

// El script lo invoca la unit directamente (ExecStart=/opt/easyzfs/easyzfs-apply.sh),
// así que el bit de ejecución tiene que venir del repo. Sin este test el fallo
// aparece como un "permission denied" repartido por los demás, que no dice qué
// hacer.
func TestApplyScriptIsExecutable(t *testing.T) {
	st, err := os.Stat("easyzfs-apply.sh")
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&0o111 == 0 {
		t.Fatalf("deploy/easyzfs-apply.sh no es ejecutable (%v). Arréglalo con:\n"+
			"  git update-index --chmod=+x deploy/easyzfs-apply.sh", st.Mode())
	}
}

// #434: si la versión nueva no llega a escuchar, apply.sh vuelve a poner la
// copia, reinicia y apunta la versión que falló. Sin esto, el servicio se
// quedaba caído y la interfaz con él.
func TestApplyFailbackWhenNewVersionDoesNotStart(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	e.broken = "2.10.0"
	e.writeExe(e.path("easyzfs.new"), "2.10.0")
	e.touch(".restart-me")

	out, err := e.run()
	if err == nil {
		t.Fatalf("un failback tiene que acabar con error\n%s", out)
	}
	if got := e.installedVersion(); got != "2.9.37" {
		t.Fatalf("tras el failback el binario dice %q, esperaba 2.9.37\n%s", got, out)
	}
	b, err := os.ReadFile(e.path(".update-failed"))
	if err != nil {
		t.Fatalf("no quedó constancia del fallo: %v\n%s", err, out)
	}
	if !strings.Contains(string(b), "version=2.10.0\n") || !strings.Contains(string(b), "from=2.9.37\n") {
		t.Fatalf(".update-failed = %q", b)
	}
	if e.exists("easyzfs.prev") || e.exists("easyzfs.prev.version") {
		t.Error("la copia sigue ahí: se ofrecería un rollback a la versión que ya corre")
	}
	log, _ := os.ReadFile(e.sysLog)
	if n := strings.Count(string(log), "restart easyzfs.service"); n != 2 {
		t.Errorf("reinicios = %d, esperaba 2 (versión nueva y vuelta atrás)\n%s", n, log)
	}
	if !strings.Contains(out, "de vuelta en 2.9.37") {
		t.Errorf("no se comprobó que la versión anterior volviera a arrancar\n%s", out)
	}
}

// #434: una actualización que arranca bien borra el fallo de una anterior.
func TestApplySuccessClearsPreviousFailure(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	if err := os.WriteFile(e.path(".update-failed"), []byte("version=2.10.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.writeExe(e.path("easyzfs.new"), "2.10.1")
	e.touch(".restart-me")
	if out, err := e.run(); err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if e.exists(".update-failed") {
		t.Error("la versión nueva arrancó y sigue el aviso de fallo")
	}
	if e.installedVersion() != "2.10.1" {
		t.Error("no se instaló la versión nueva")
	}
}

// #434: la copia que se reinstala es la de ESTA pasada. Si no se pudo hacer,
// no se pone una vieja que hubiera quedado de antes.
func TestApplyNoFailbackToStaleCopy(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	e.broken = "2.10.0"
	e.writeExe(e.path("easyzfs.new"), "2.10.0")
	e.writeExe(e.path("easyzfs.prev"), "2.9.30")
	e.touch(".restart-me")
	// El binario instalado no se puede leer: la copia de esta pasada falla.
	if err := os.Chmod(e.bin, 0o111); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("como root el chmod no impide la copia")
	}
	out, err := e.run()
	if err == nil {
		t.Fatalf("esperaba error\n%s", out)
	}
	if got := e.installedVersion(); got == "2.9.30" {
		t.Fatalf("se reinstaló una copia vieja\n%s", out)
	}
	if !e.exists(".update-failed") {
		t.Error("sin constancia del fallo")
	}
}
