package scheduler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
)

// #395: el job crea con su id en el nombre y poda solo lo suyo (más lo
// anterior a #395). Antes el job 5 (retención 1d) se llevaba los del job 6.
func TestJobDeSnapshotPodaSoloLoSuyo(t *testing.T) {
	dir := t.TempDir()
	logf := filepath.Join(dir, "zfs.log")
	table := "tank/datos@easyzfs-auto-20200101-0000-j5\t1500000000\n" +
		"tank/datos@easyzfs-auto-20200101-0000-j6\t1500000000\n" +
		"tank/datos@easyzfs-auto-20200101-0100\t1500000000\n"
	tablef := filepath.Join(dir, "table.tsv")
	if err := os.WriteFile(tablef, []byte(table), 0o644); err != nil {
		t.Fatal(err)
	}
	bins := map[string]string{
		"zfs": "#!/bin/sh\n" +
			"if [ \"$1\" = list ]; then cat " + tablef + "; exit 0; fi\n" +
			"echo \"$*\" >> " + logf + "; exit 0\n",
		"sudo": "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n",
	}
	for name, body := range bins {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	s := &Scheduler{actions: actions.NewService(d)}
	j := Job{ID: 5, Tipo: "snapshot", Target: "tank/datos", Retention: "1d", CreatedAt: time.Unix(1500000000, 0)}
	if err := s.execute(context.Background(), j); err != nil {
		t.Fatal(err)
	}

	b, _ := os.ReadFile(logf)
	log := string(b)
	var creado, destruidos []string
	for _, l := range strings.Split(strings.TrimSpace(log), "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) > 0 && f[0] == "snapshot":
			creado = append(creado, f[len(f)-1])
		case len(f) > 1 && f[0] == "destroy":
			destruidos = append(destruidos, f[1])
		}
	}
	if len(creado) != 1 || !strings.HasSuffix(creado[0], "-j5") {
		t.Errorf("creado %v, esperaba un snapshot con sufijo -j5\n%s", creado, log)
	}
	want := "tank/datos@easyzfs-auto-20200101-0000-j5 tank/datos@easyzfs-auto-20200101-0100"
	if strings.Join(destruidos, " ") != want {
		t.Errorf("destruidos %v, esperaba %s", destruidos, want)
	}
}
