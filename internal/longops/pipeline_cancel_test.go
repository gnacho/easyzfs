// pipeline_cancel_test.go — la replicación lanza su pipeline con StartDirect
// ("bash -c 'zfs send … | zfs recv …'"), así que cancelar tiene que alcanzar a
// los NIETOS, no solo al bash que los parió. Depende de Setpgid en
// executil.newCmd y del Kill(-pgid) de Cancel; el test de cancelación que había
// usaba un `sleep` suelto, que no ejercita nada de eso.
package longops

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/hub"
)

// markerFile crea un fichero cuyo nombre es único, para poder reconocer en
// `ps` los procesos del pipeline (`tail -f <fichero>`).
func markerFile(t *testing.T, tag string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "easyzfs-"+tag+"-"+time.Now().Format("150405.000000"))
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// descendants cuenta procesos vivos cuya línea de comando contiene marker.
func descendants(t *testing.T, marker string) int {
	t.Helper()
	out, err := exec.Command("ps", "-eo", "args").Output()
	if err != nil {
		t.Skipf("sin ps utilizable: %v", err)
	}
	n := 0
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, marker) && !strings.Contains(l, "ps -eo") {
			n++
		}
	}
	return n
}

func TestCancelKillsPipelineGrandchildren(t *testing.T) {
	m := New(hub.NewHub())
	marker := markerFile(t, "probe")

	// Dos procesos unidos por una tubería, como el pipeline de replicación:
	// tail bloquea y cat espera, los dos nietos del bash. El shell NO va
	// elevado (StartDirect), igual que en producción.
	script := "set -o pipefail; tail -f " + marker + " | cat"
	op, err := m.StartDirect("replication", "tank/docs", "bash", "-c", script)
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	// Esperar a que el pipeline esté realmente arriba.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && descendants(t, marker) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if n := descendants(t, marker); n == 0 {
		t.Fatal("el pipeline no llegó a arrancar")
	}

	if err := m.Cancel(op.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	// 1) La op tiene que cerrar. Si los nietos sobreviven con el stdout
	//    heredado, watch se queda esperando EOF y la op no sale de "running"
	//    jamás, dejando RunningFor(target) en true para siempre.
	waitStatus(t, m, op.ID, StatusCanceled)

	// 2) Y los nietos tienen que haber muerto, no quedarse huérfanos
	//    escribiendo en un pool.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && descendants(t, marker) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if n := descendants(t, marker); n > 0 {
		t.Errorf("%d proceso(s) del pipeline siguen vivos tras cancelar: el SIGKILL no alcanzó al grupo", n)
	}
}

// La variante elevada (Start) comparte el mismo newCmd, así que también tiene
// que matar el grupo. Sin sudo en el PATH de los tests corre tal cual.
func TestCancelKillsGroupWhenElevatedPathUsed(t *testing.T) {
	m := New(hub.NewHub())
	marker := markerFile(t, "elev")

	op, err := m.Start("rewrite", "tank/docs", "bash", "-c", "tail -f "+marker+" | cat")
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && descendants(t, marker) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if err := m.Cancel(op.ID); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	waitStatus(t, m, op.ID, StatusCanceled)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && descendants(t, marker) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	if n := descendants(t, marker); n > 0 {
		t.Errorf("%d proceso(s) vivos tras cancelar", n)
	}
}
