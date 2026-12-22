package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestUpdater devuelve un updater con el directorio de actualización creado
// y las units de reinicio fingidas presentes, que es el estado normal de un
// host instalado.
func newTestUpdater(t *testing.T) *Updater {
	t.Helper()
	dir := t.TempDir()
	u := New("2.9.38", dir, "")
	if err := os.MkdirAll(u.updateDir(), 0o750); err != nil {
		t.Fatal(err)
	}
	unitDir := filepath.Join(dir, "units")
	if err := os.MkdirAll(unitDir, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"easyzfs-update.path", "easyzfs-update.service"} {
		if err := os.WriteFile(filepath.Join(unitDir, n), []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	u.restartPathUnit = filepath.Join(unitDir, "easyzfs-update.path")
	u.restartServiceUnit = filepath.Join(unitDir, "easyzfs-update.service")
	return u
}

// writePrev deja una copia del binario anterior que responde a -version, que es
// lo que deja deploy/easyzfs-apply.sh al aplicar una actualización.
func writePrev(t *testing.T, u *Updater, version string) {
	t.Helper()
	body := "#!/usr/bin/env bash\necho " + version + "\n"
	if err := os.WriteFile(u.PrevBinary(), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.prevVersionFile(), []byte(version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Sin copia, Status no debe anunciar un rollback: la UI se guía por ese campo y
// ofrecer el botón sin copia era justamente el bug (#229).
func TestStatusHidesRollbackWithoutCopy(t *testing.T) {
	u := newTestUpdater(t)
	if v := u.Status().RollbackVersion; v != "" {
		t.Fatalf("Status anuncia rollback a %q sin copia alguna", v)
	}
	if err := u.Rollback(); err == nil {
		t.Fatal("Rollback debería fallar sin copia")
	}
	if _, err := os.Stat(u.RollbackFlag()); err == nil {
		t.Error("se puso la bandera de rollback sin copia que instalar")
	}
}

// Con la copia que deja la unit, Status dice a qué versión se volvería y
// Rollback pone la bandera que easyzfs-update.path vigila.
func TestRollbackWithCopyFlagsTheUnit(t *testing.T) {
	u := newTestUpdater(t)
	writePrev(t, u, "2.9.37")

	if v := u.Status().RollbackVersion; v != "2.9.37" {
		t.Fatalf("Status dice %q, esperaba 2.9.37", v)
	}
	if err := u.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if _, err := os.Stat(u.RollbackFlag()); err != nil {
		t.Fatalf("no se puso %s: %v", u.RollbackFlag(), err)
	}
	// El rollback NO toca el binario por su cuenta: eso es trabajo de la unit,
	// que es la única con permiso sobre INSTALL_BIN.
	if _, err := os.Stat(u.PrevBinary()); err != nil {
		t.Errorf("la copia desapareció antes de que la unit la usara: %v", err)
	}
}

// Una copia vacía es lo que deja el placeholder del primer apply. Instalarla
// deja el servicio muerto y sin interfaz desde la que arreglarlo.
func TestRollbackRefusesEmptyCopy(t *testing.T) {
	u := newTestUpdater(t)
	if err := os.WriteFile(u.PrevBinary(), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if v := u.Status().RollbackVersion; v != "" {
		t.Errorf("Status anuncia rollback a %q con una copia vacía", v)
	}
	if err := u.Rollback(); err == nil {
		t.Fatal("Rollback debería rechazar una copia vacía")
	}
}

// Una copia con contenido pero que no ejecuta (truncada, de otra arquitectura,
// no ELF) pasa cualquier comprobación de tamaño o de permisos.
func TestRollbackRefusesCopyThatDoesNotRun(t *testing.T) {
	u := newTestUpdater(t)
	if err := os.WriteFile(u.PrevBinary(), []byte("\x7fELF basura truncada"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(u.prevVersionFile(), []byte("2.9.37\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := u.Rollback()
	if err == nil {
		t.Fatal("Rollback debería rechazar una copia que no arranca")
	}
	if !strings.Contains(err.Error(), "no arranca") {
		t.Errorf("error poco claro: %v", err)
	}
	if _, err := os.Stat(u.RollbackFlag()); err == nil {
		t.Error("se puso la bandera con una copia que no arranca")
	}
}

// Sin las units de reinicio la bandera no la lee nadie: el rollback se quedaría
// esperando un reinicio que nunca llega.
func TestRollbackRequiresRestartUnits(t *testing.T) {
	u := newTestUpdater(t)
	writePrev(t, u, "2.9.37")
	u.restartPathUnit = filepath.Join(t.TempDir(), "no-existe.path")

	if err := u.Rollback(); err == nil {
		t.Fatal("Rollback debería fallar sin las units de reinicio")
	}
	if _, err := os.Stat(u.RollbackFlag()); err == nil {
		t.Error("se puso una bandera que nadie va a leer")
	}
}

// Si la unit guardó la copia pero no supo decir su versión (binario anterior
// sin -version), el rollback sigue siendo posible: la copia es lo que importa.
func TestRollbackWithUnknownVersionStillWorks(t *testing.T) {
	u := newTestUpdater(t)
	writePrev(t, u, "2.9.37")
	if err := os.Remove(u.prevVersionFile()); err != nil {
		t.Fatal(err)
	}
	if v := u.Status().RollbackVersion; v != "unknown" {
		t.Fatalf("Status dice %q, esperaba unknown", v)
	}
	if err := u.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
}

// Un binario anterior a la opción -version sale con 2 ante un flag desconocido.
// Eso prueba que arrancó, así que el rollback debe aceptarlo: es justo lo que
// encuentra el primer rollback de un host que venía de una versión antigua.
func TestRollbackAcceptsBinaryWithoutVersionFlag(t *testing.T) {
	u := newTestUpdater(t)
	body := "#!/usr/bin/env bash\necho 'flag provided but not defined: -version' >&2\nexit 2\n"
	if err := os.WriteFile(u.PrevBinary(), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if v := u.Status().RollbackVersion; v != "unknown" {
		t.Fatalf("Status dice %q, esperaba unknown", v)
	}
	if err := u.Rollback(); err != nil {
		t.Fatalf("Rollback rechazó un binario válido sin -version: %v", err)
	}
	if _, err := os.Stat(u.RollbackFlag()); err != nil {
		t.Errorf("no se puso la bandera: %v", err)
	}
}
