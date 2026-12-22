// pipeline_test.go — #235: el shell que une el pipeline NO va elevado, pero los
// zfs de dentro sí. Antes se hacía al revés (`sudo -n bash -c "zfs send | zfs
// recv"`), y como ningún sudoers de EasyZFS autoriza bash, sudo rechazaba la
// transferencia entera con "a password is required": toda la replicación, con
// destino local incluido, estaba rota en cualquier instalación no-root.
package replication

import (
	"strings"
	"testing"

	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/longops"
)

func pipelineRunner(t *testing.T) *Runner {
	t.Helper()
	return NewRunner(nil, longops.New(hub.NewHub()), hub.NewHub(), nil, t.TempDir(), false)
}

func TestPipelineElevatesZFSNotTheShell(t *testing.T) {
	t.Cleanup(func() { executil.SetSudoForTest(false); executil.SetHostNSForTest(false) })
	executil.SetSudoForTest(true)
	executil.SetHostNSForTest(false)

	r := pipelineRunner(t)
	local := &Job{ID: 1, Source: "tank/a", DestType: "local", DestDataset: "tank/b"}
	got := r.pipeline(local, "tank/a@ezrepl-1-x", "")

	// Los dos extremos del pipe tienen que ir elevados por separado.
	if n := strings.Count(got, "sudo -n zfs"); n != 2 {
		t.Errorf("pipeline local tiene %d comandos elevados, esperados 2 (send y recv):\n  %s", n, got)
	}
	if strings.Contains(got, "sudo -n bash") || strings.HasPrefix(got, "sudo") {
		t.Errorf("el shell del pipeline va elevado:\n  %s", got)
	}
}

func TestPipelineDoesNotElevateSSH(t *testing.T) {
	t.Cleanup(func() { executil.SetSudoForTest(false); executil.SetHostNSForTest(false) })
	executil.SetSudoForTest(true)
	executil.SetHostNSForTest(false)

	r := pipelineRunner(t)
	remote := &Job{ID: 2, Source: "tank/a", DestType: "ssh", DestDataset: "tank/b",
		Host: "nas", User: "root", Port: 22}
	got := r.pipeline(remote, "tank/a@ezrepl-2-x", "")

	if strings.Contains(got, "sudo -n ssh") {
		t.Errorf("ssh va elevado; autorizarlo en el sudoers sería root vía ProxyCommand:\n  %s", got)
	}
	// El send local sí, y solo él: el recv remoto corre en el otro host.
	if n := strings.Count(got, "sudo -n zfs"); n != 1 {
		t.Errorf("pipeline SSH tiene %d comandos elevados, esperado 1 (solo el send local):\n  %s", n, got)
	}
	if !strings.Contains(got, "'zfs recv -s tank/b'") {
		t.Errorf("el recv remoto no debe llevar prefijo local:\n  %s", got)
	}
}

// Con el helper de namespace activo el prefijo lo incluye, igual que haría Run.
func TestPipelineUsesHostNSHelper(t *testing.T) {
	t.Cleanup(func() { executil.SetSudoForTest(false); executil.SetHostNSForTest(false) })
	executil.SetSudoForTest(true)
	executil.SetHostNSForTest(true)

	r := pipelineRunner(t)
	j := &Job{ID: 3, Source: "tank/a", DestType: "local", DestDataset: "tank/b"}
	got := r.pipeline(j, "tank/a@ezrepl-3-x", "")
	if !strings.Contains(got, "easyzfs-hostns zfs send") {
		t.Errorf("el send no pasa por el helper de namespace:\n  %s", got)
	}
}

// Y como root no se antepone nada: ni sudo ni espacios de más.
func TestPipelineCleanAsRoot(t *testing.T) {
	t.Cleanup(func() { executil.SetSudoForTest(false); executil.SetHostNSForTest(false) })
	executil.SetSudoForTest(false)
	executil.SetHostNSForTest(false)

	r := pipelineRunner(t)
	j := &Job{ID: 4, Source: "tank/a", DestType: "local", DestDataset: "tank/b"}
	got := r.pipeline(j, "tank/a@ezrepl-4-x", "")
	if want := "set -o pipefail; zfs send -v tank/a@ezrepl-4-x | zfs recv -s tank/b"; got != want {
		t.Errorf("pipeline como root:\n  got  %s\n  want %s", got, want)
	}
}
