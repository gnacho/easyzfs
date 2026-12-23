// plan_helpers_test.go — el aviso de helpers root desfasados dentro del plan.
// En un host anterior a #290 la sincronización automática no arranca sola (la
// hace el easyzfs-apply.sh instalado, y el viejo no sincroniza nada), así que
// este aviso es la única vía por la que el administrador se entera de que tiene
// que volver a pasar el instalador.
package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/deploy"
)

// planListo — un updater con las units de reinicio en su sitio, para que el
// único check que pueda chirriar sea el de los helpers.
func planListo(t *testing.T) *Updater {
	t.Helper()
	tmp := t.TempDir()
	u := New("2.9.9", tmp, "")
	u.restartPathUnit = filepath.Join(tmp, "easyzfs-update.path")
	u.restartServiceUnit = filepath.Join(tmp, "easyzfs-update.service")
	for _, p := range []string{u.restartPathUnit, u.restartServiceUnit} {
		if err := os.WriteFile(p, []byte("[Unit]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func checkDelPlan(t *testing.T, p Plan, id string) Check {
	t.Helper()
	for _, c := range p.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("el plan no trae el check %q", id)
	return Check{}
}

// Lo que no puede volver a pasar: binario al día, easyzfs-sysd de hace meses y
// la interfaz sin decir nada.
func TestPlanAvisaDeHelpersDesfasados(t *testing.T) {
	u := planListo(t)
	u.staleHelpers = func() []deploy.State {
		return []deploy.State{
			{Name: "easyzfs-sysd", Path: "/usr/local/libexec/easyzfs-sysd", Status: deploy.StateStale},
			{Name: "easyzfs-hostns", Path: "/usr/local/libexec/easyzfs-hostns", Status: deploy.StateMissing},
		}
	}

	plan := u.Plan()
	c := checkDelPlan(t, plan, "helpers")
	if c.Status != "warn" {
		t.Errorf("estado %q, esperaba warn", c.Status)
	}
	// El aviso tiene que decir QUÉ pasa con CADA helper: uno es viejo y el otro
	// no está, y lo segundo rompe entero lo que lo necesita.
	for _, quiero := range []string{
		"/usr/local/libexec/easyzfs-sysd",
		"/usr/local/libexec/easyzfs-hostns",
		"another version",
		"not installed",
	} {
		if !strings.Contains(c.Summary, quiero) {
			t.Errorf("el aviso no menciona %q:\n%s", quiero, c.Summary)
		}
	}
	// Y tiene que decir CÓMO se arregla: el servicio no corre como root y no
	// puede hacerlo solo, así que sin el comando el aviso no sirve de nada.
	if !strings.Contains(c.Summary, "install.sh") {
		t.Errorf("el aviso no dice cómo arreglarlo:\n%s", c.Summary)
	}
	// Avisar no es bloquear: actualizar es justamente lo que lo arregla, y
	// bloquear dejaría el host atascado en la versión con el problema.
	if !plan.CanApply {
		t.Error("un helper desfasado impide actualizar; actualizar es el arreglo")
	}
}

// Con los helpers al día el check pasa y no mete ruido: un aviso permanente no
// lo lee nadie.
func TestPlanNoAvisaConHelpersAlDia(t *testing.T) {
	u := planListo(t)
	u.staleHelpers = func() []deploy.State { return nil }

	c := checkDelPlan(t, u.Plan(), "helpers")
	if c.Status != "pass" {
		t.Errorf("estado %q, esperaba pass", c.Status)
	}
	if strings.Contains(c.Summary, "install.sh") {
		t.Errorf("ofrece el arreglo sin haber nada que arreglar:\n%s", c.Summary)
	}
}

// Un updater sin la función puesta (construido a mano, no con New) no puede
// dejar el plan cojo ni explotar: el plan es lo que mira el administrador antes
// de actualizar.
func TestPlanSobreviveSinInspeccionDeHelpers(t *testing.T) {
	u := planListo(t)
	u.staleHelpers = nil

	plan := u.Plan()
	c := checkDelPlan(t, plan, "helpers")
	if c.Status != "pass" {
		t.Errorf("estado %q, esperaba pass", c.Status)
	}
	if !plan.CanApply {
		t.Error("CanApply=false sin ningún check en fail")
	}
}

// El plan sigue trayendo todos los checks que la interfaz espera. Añadir uno
// nuevo no puede desplazar a los demás: se pintan por su id.
func TestPlanMantieneLosChecksAnteriores(t *testing.T) {
	u := planListo(t)
	plan := u.Plan()
	for _, id := range []string{"disk_space", "write_perms", "no_concurrent", "restart_ready", "helpers"} {
		c := checkDelPlan(t, plan, id)
		if c.Title == "" || c.Summary == "" {
			t.Errorf("%s: check sin título o sin resumen (%+v)", id, c)
		}
	}
}
