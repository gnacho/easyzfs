// dest_retention_test.go — retención de snapshots ezrepl-* en el destino (#474).
package replication

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/db"
)

func destName(dest string, ago time.Duration, id string) string {
	return dest + "@" + SnapPrefix + time.Now().Add(-ago).Format("20060102-150405") + "-j" + id
}

func TestPruneDestAplicaRetencion(t *testing.T) {
	_, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.Retention = "1w"
	day := 24 * time.Hour
	viejo30 := destName("bak/a", 30*day, "1")
	viejo10 := destName("bak/a", 10*day, "1")
	reciente := destName("bak/a", 1*day, "1")
	otroJob := destName("bak/a", 30*day, "2")
	origen := destName("tank/a", 30*day, "1")
	manual := "bak/a@manual-2020"
	seed := strings.Join([]string{viejo30, viejo10, reciente, otroJob, origen, manual}, "\n") + "\n"
	snapsFile := filepath.Join(stateDir, "snaps")
	if err := os.WriteFile(snapsFile, []byte(seed), 0o644); err != nil {
		t.Fatal(err)
	}

	r.pruneDest(context.Background(), j)

	quedan := map[string]bool{}
	for _, s := range strings.Fields(readLog(t, snapsFile)) {
		quedan[s] = true
	}
	for _, s := range []string{viejo30, viejo10} {
		if quedan[s] {
			t.Errorf("%s supera la retención de 1w y sigue en el destino", s)
		}
	}
	for _, s := range []string{reciente, otroJob, origen, manual} {
		if !quedan[s] {
			t.Errorf("%s no debía borrarse (dentro de retención, de otro job, del origen o manual)", s)
		}
	}
}

// El más reciente es la base del próximo incremental: se conserva aunque sea
// más viejo que la retención (job pausado meses y reactivado).
func TestPruneDestConservaSiempreElUltimo(t *testing.T) {
	_, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.Retention = "1w"
	day := 24 * time.Hour
	a := destName("bak/a", 90*day, "1")
	b := destName("bak/a", 60*day, "1")
	snapsFile := filepath.Join(stateDir, "snaps")
	if err := os.WriteFile(snapsFile, []byte(a+"\n"+b+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.pruneDest(context.Background(), j)
	got := strings.Fields(readLog(t, snapsFile))
	if len(got) != 1 || got[0] != b {
		t.Errorf("debía quedar solo el más reciente %s, quedan %v", b, got)
	}
}

func TestRetencionStoreYValidacion(t *testing.T) {
	d, err := db.Open(t.TempDir() + "/t.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	st := NewStore(d)
	j := localJob()
	id, err := st.Create(ctx, j)
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Retention != DefaultRetention {
		t.Errorf("retención por defecto = %q, esperaba %q", got.Retention, DefaultRetention)
	}
	if err := st.SetRetention(ctx, id, "3m"); err != nil {
		t.Fatal(err)
	}
	list, err := st.List(ctx)
	if err != nil || len(list) != 1 || list[0].Retention != "3m" {
		t.Errorf("tras SetRetention(3m): %+v err=%v", list, err)
	}
	j.Retention = "5x"
	if j.Validate() == nil {
		t.Errorf("retención '5x' debía rechazarse")
	}
}

// Cableado: una ejecución correcta poda el destino (postSuccess → pruneDest).
func TestRunPodaElDestino(t *testing.T) {
	_, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.Retention = "1w"
	day := 24 * time.Hour
	viejo := destName("bak/a", 60*day, "1")
	base := destName("bak/a", 30*day, "1")
	snapsFile := filepath.Join(stateDir, "snaps")
	if err := os.WriteFile(snapsFile, []byte(viejo+"\n"+base+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("run: %v", err)
	}
	s := readLog(t, snapsFile)
	if strings.Contains(s, viejo) {
		t.Errorf("tras una ejecución correcta %s sigue en el destino:\n%s", viejo, s)
	}
	if !strings.Contains(s, base) {
		t.Errorf("el más reciente del destino %s no debía borrarse:\n%s", base, s)
	}
}
