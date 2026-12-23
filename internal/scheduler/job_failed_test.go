// job_failed_test.go — un job que falla avisa (alerta job_failed) y el aviso
// se despeja cuando el job vuelve a ir bien (#472).
package scheduler

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
)

type llamada struct {
	op, level, source, target, kind string
	params                          map[string]any
}

type alerterEspia struct{ llamadas []llamada }

func (a *alerterEspia) RaiseKind(_ context.Context, level, source, target, _, kind string, params map[string]any) {
	a.llamadas = append(a.llamadas, llamada{"raise", level, source, target, kind, params})
}

func (a *alerterEspia) ClearKind(_ context.Context, source, kind string) {
	a.llamadas = append(a.llamadas, llamada{op: "clear", source: source, kind: kind})
}

func TestJobFallidoAvisaYSeDespejaAlIrBien(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "falla")
	zpool := "#!/bin/sh\nif [ -e " + flag + " ]; then echo 'cannot open ssd: no such pool' >&2; exit 1; fi\nexit 0\n"
	sudo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"
	for name, body := range map[string]string{"zpool": zpool, "sudo": sudo} {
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
	ctx := context.Background()
	if err := db.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	st := NewStore(d)
	id, err := st.Create(ctx, &Job{Tipo: "trim", Target: "ssd", Schedule: "daily@03:00", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s := New(st, actions.NewService(d), hub.NewHub(), nil)
	spy := &alerterEspia{}
	s.SetAlerter(spy)
	src := fmt.Sprintf("job:%d", id)

	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s.runJob(ctx, Job{ID: id, Tipo: "trim", Target: "ssd"})
	if len(spy.llamadas) != 1 {
		t.Fatalf("tras el fallo: %d llamadas al alerter, esperaba 1 (%+v)", len(spy.llamadas), spy.llamadas)
	}
	c := spy.llamadas[0]
	if c.op != "raise" || c.level != "warn" || c.source != src || c.target != "tasks" || c.kind != JobFailedKind {
		t.Errorf("aviso de fallo = %+v, esperaba raise warn %s tasks %s", c, src, JobFailedKind)
	}
	if c.params["task"] != "trim ssd" || !strings.Contains(fmt.Sprint(c.params["error"]), "no such pool") {
		t.Errorf("params = %+v, esperaba task 'trim ssd' y el error de zpool", c.params)
	}

	if err := os.Remove(flag); err != nil {
		t.Fatal(err)
	}
	s.runJob(ctx, Job{ID: id, Tipo: "trim", Target: "ssd"})
	if len(spy.llamadas) != 2 || spy.llamadas[1].op != "clear" || spy.llamadas[1].source != src ||
		spy.llamadas[1].kind != JobFailedKind {
		t.Errorf("tras ir bien: %+v, esperaba un clear de %s/%s", spy.llamadas, src, JobFailedKind)
	}
}

func TestReportJobRecortaErroresLargos(t *testing.T) {
	spy := &alerterEspia{}
	ReportJob(context.Background(), spy, "repl:7", "replication a → b", false, strings.Repeat("x", 1000))
	if len(spy.llamadas) != 1 {
		t.Fatalf("%d llamadas, esperaba 1", len(spy.llamadas))
	}
	if n := len([]rune(fmt.Sprint(spy.llamadas[0].params["error"]))); n != maxErrAlert+1 {
		t.Errorf("error de %d runas, esperaba %d (recortado + …)", n, maxErrAlert+1)
	}
	ReportJob(context.Background(), nil, "repl:7", "x", false, "boom") // sin alerter: no-op
}
