// job_busy_test.go — un job que coincide con la misma operación ya en curso
// (scrub/resilver, TRIM, test SMART) queda omitido, sin aviso job_failed (#476).
package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

const fakeSudo = "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"

// smartctl falso: sda tiene un test en marcha, sdb no responde.
const fakeSmartctl = `#!/bin/sh
dev="$3"
echo "smartctl 7.4 2023-08-01 r5530 [x86_64-linux] (local build)"
echo "Copyright (C) 2002-23, Bruce Allen, Christian Franke, www.smartmontools.org"
echo
case "$dev" in
  /dev/sda) echo "Can't start self-test without aborting current test (90% remaining),"
            echo "add '-t force' option to override, or run 'smartctl -X' to abort test."; exit 4 ;;
  *) echo "Read Device Identity failed: Input/output error"; exit 2 ;;
esac
`

func busyHarness(t *testing.T, zpool string, disks []model.Disk) (*Scheduler, *Store, *alerterEspia) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"zpool": zpool, "sudo": fakeSudo, "smartctl": fakeSmartctl} {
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
	st := NewStore(d)
	s := New(st, actions.NewService(d), hub.NewHub(), func() []model.Disk { return disks })
	spy := &alerterEspia{}
	s.SetAlerter(spy)
	return s, st, spy
}

func TestScrubEnCursoQuedaOmitidoSinAviso(t *testing.T) {
	zpool := "#!/bin/sh\necho \"cannot scrub tank: currently scrubbing; use 'zpool scrub -s' to cancel scrub\" >&2\nexit 1\n"
	s, st, spy := busyHarness(t, zpool, nil)
	ctx := context.Background()
	id, err := st.Create(ctx, &Job{Tipo: "scrub", Target: "tank", Schedule: "weekly:sun@03:00", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s.runJob(ctx, Job{ID: id, Tipo: "scrub", Target: "tank"})
	if len(spy.llamadas) != 0 {
		t.Errorf("scrub ya en curso: %d llamadas al alerter, esperaba 0 (%+v)", len(spy.llamadas), spy.llamadas)
	}
	j, err := st.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(j.LastResult, "omitido: ") || !strings.Contains(j.LastResult, "currently scrubbing") {
		t.Errorf("last_result = %q, esperaba 'omitido: ...currently scrubbing...'", j.LastResult)
	}
}

func TestSmartTestEnCursoEsErrBusy(t *testing.T) {
	s, _, _ := busyHarness(t, "#!/bin/sh\nexit 0\n", nil)
	err := s.actions.SmartTest(context.Background(), "t", "sda", "short")
	if !errors.Is(err, actions.ErrBusy) {
		t.Errorf("smartctl con test en marcha: err = %v, esperaba ErrBusy", err)
	}
	err = s.actions.SmartTest(context.Background(), "t", "sdb", "short")
	if err == nil || errors.Is(err, actions.ErrBusy) || !strings.Contains(err.Error(), "Read Device Identity failed") {
		t.Errorf("smartctl fallido: err = %v, esperaba el motivo de smartctl y no ErrBusy", err)
	}
}

// En target 'all', un disco con un test en marcha no tapa el fallo real de otro.
func TestSmartAllElFalloRealGanaAlOcupado(t *testing.T) {
	disks := []model.Disk{{Dev: "sda", Smart: "ok"}, {Dev: "sdb", Smart: "ok"}}
	s, st, spy := busyHarness(t, "#!/bin/sh\nexit 0\n", disks)
	ctx := context.Background()
	id, err := st.Create(ctx, &Job{Tipo: "smart_short", Target: "all", Schedule: "daily@03:00", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s.runJob(ctx, Job{ID: id, Tipo: "smart_short", Target: "all"})
	if len(spy.llamadas) != 1 || spy.llamadas[0].op != "raise" {
		t.Fatalf("sdb falla de verdad: esperaba 1 raise, hay %+v", spy.llamadas)
	}
}
