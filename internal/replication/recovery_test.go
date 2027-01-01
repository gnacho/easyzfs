package replication

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/db"
)

func estado(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Un primer envío completo cortado deja en el destino una recepción a medias.
// Si es de este job se descarta y se repite: antes fallaba para siempre.
func TestPrimerEnvioCortadoSeRepite(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	estado(t, stateDir, "partial_full", "tank/a@ezrepl-20261220-030001-j1")
	j := localJob()
	if err := newTestRunner(t).run(context.Background(), j); err != nil {
		t.Fatalf("debería recuperarse: %v", err)
	}
	l := readLog(t, logFile)
	if strings.Count(l, "zfs recv -A bak/a") != 1 || strings.Contains(l, "destroy -r") {
		t.Errorf("esperaba un recv -A y ningún destroy -r:\n%s", l)
	}
	if j.LastBookmark == "" {
		t.Error("el envío no quedó registrado")
	}
}

// La recepción a medias de otro job o de otra herramienta no se toca.
func TestRecepcionAjenaNoSeDescarta(t *testing.T) {
	for _, ajeno := range []string{"tank/a@ezrepl-20261220-030001-j2", "tank/a@manual", "tank/b@ezrepl-20261220-030001-j1"} {
		logFile, stateDir := fakeBin(t)
		estado(t, stateDir, "partial_full", ajeno)
		j := localJob()
		j.ForceFull = true
		err := newTestRunner(t).run(context.Background(), j)
		if err == nil || !strings.Contains(err.Error(), "zfs receive -A bak/a") {
			t.Errorf("%s: el error debe decir cómo seguir: %v", ajeno, err)
		}
		if l := readLog(t, logFile); strings.Contains(l, "recv -A") || strings.Contains(l, "destroy -r") {
			t.Errorf("%s: se tocó el destino:\n%s", ajeno, l)
		}
	}
}

// Un destino que ya existe y no es copia de este job tampoco.
func TestPrimerEnvioConDestinoOcupadoLoExplica(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	estado(t, stateDir, "dest_bak_a", "otro/x@manual\n")
	j := localJob()
	j.ForceFull = true
	err := newTestRunner(t).run(context.Background(), j)
	if err == nil || !strings.Contains(err.Error(), "ya existe") {
		t.Errorf("el error debe explicar que el destino ya existe: %v", err)
	}
	if l := readLog(t, logFile); strings.Contains(l, "recv -A") || strings.Contains(l, "destroy -r") {
		t.Errorf("se tocó el destino:\n%s", l)
	}
}

// Si no se puede crear el bookmark, la copia ya está en el destino: su
// snapshot se conserva y sirve de base. Antes se borraba y el siguiente envío
// acababa destruyendo el destino (con force_full) o fallando siempre.
func TestSinBookmarkSigueElIncremental(t *testing.T) {
	for _, primero := range []bool{true, false} {
		logFile, stateDir := fakeBin(t)
		r := newTestRunner(t)
		j := localJob()
		j.ForceFull = true
		if !primero {
			primerEnvio(t, r, j)
		}
		estado(t, stateDir, "fail_bookmark", "1")
		primerEnvio(t, r, j)
		os.Remove(filepath.Join(stateDir, "fail_bookmark"))
		if err := r.run(context.Background(), j); err != nil {
			t.Fatalf("primero=%v: %v", primero, err)
		}
		l := readLog(t, logFile)
		if strings.Contains(l, "destroy -r") {
			t.Errorf("primero=%v: se destruyó el destino:\n%s", primero, l)
		}
		if !strings.Contains(l, "send -v -i tank/a@ezrepl-") {
			t.Errorf("primero=%v: el incremental debía partir del snapshot:\n%s", primero, l)
		}
	}
}

// El proceso muere entre el final del envío y el registro: el destino va por
// delante del bookmark, pero la base común sigue en el origen.
func TestCorteTrasElEnvioNoDestruyeElDestino(t *testing.T) {
	viejo, nuevo := "tank/a@ezrepl-20261220-030001-j1", "tank/a@ezrepl-20261221-030001-j1"
	for _, last := range []string{"", "ezrepl-20261220-030001-j1"} {
		logFile, stateDir := fakeBin(t)
		estado(t, stateDir, "snaps", viejo+"\n"+nuevo+"\n")
		estado(t, stateDir, "bookmarks", "tank/a#ezrepl-last-j1 "+viejo+"\n")
		estado(t, stateDir, "dest_bak_a", nuevo+"\n")
		j := localJob()
		j.ForceFull = true
		j.LastBookmark = last
		if err := newTestRunner(t).run(context.Background(), j); err != nil {
			t.Fatalf("last=%q: %v", last, err)
		}
		l := readLog(t, logFile)
		if strings.Contains(l, "destroy -r") || !strings.Contains(l, "send -v -i "+nuevo+" ") {
			t.Errorf("last=%q: esperaba un incremental desde %s sin destruir nada:\n%s", last, nuevo, l)
		}
	}
}

// Sin poder mirar qué hay en el destino no se destruye.
func TestForceFullSinPoderComprobarNoDestruye(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	estado(t, stateDir, "fail_incr", "1")
	estado(t, stateDir, "fail_list_guid", "1")
	j := localJob()
	j.ForceFull = true
	j.LastBookmark = "ezrepl-20261220-030001-j1"
	err := newTestRunner(t).run(context.Background(), j)
	if err == nil || !strings.Contains(err.Error(), "no se ha tocado") {
		t.Errorf("error: %v", err)
	}
	if l := readLog(t, logFile); strings.Contains(l, "destroy -r") {
		t.Errorf("se destruyó el destino:\n%s", l)
	}
}

// Con tres jobs del mismo origen, la poda de uno no se lleva los snapshots
// que otro job necesita. Los de jobs borrados sí se recogen.
func TestPruneNoTocaLosDeOtrosJobs(t *testing.T) {
	_, stateDir := fakeBin(t)
	r := newTestRunner(t)
	d, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	r.store = NewStore(d)
	var j *Job
	for _, dest := range []string{"bak/1", "bak/2", "bak/3"} {
		j = localJob()
		j.DestDataset = dest
		if j.ID, err = r.store.Create(context.Background(), j); err != nil {
			t.Fatal(err)
		}
	}
	estado(t, stateDir, "snaps", strings.Join([]string{
		"tank/a@ezrepl-20261201-030000",    // sin dueño: se poda
		"tank/a@ezrepl-20261202-030000-j9", // de un job borrado: se poda
		"tank/a@ezrepl-20261203-030000-j1",
		"tank/a@ezrepl-20261204-030000-j2",
		"tank/a@ezrepl-20261205-030000-j3",
		"tank/a@ezrepl-20261206-030000-j3",
	}, "\n")+"\n")
	r.prune(context.Background(), j)
	got := strings.Fields(readLog(t, filepath.Join(stateDir, "snaps")))
	if len(got) != 4 || !strings.HasSuffix(got[0], "-j1") || !strings.HasSuffix(got[1], "-j2") {
		t.Errorf("quedan %v", got)
	}
}
