package replication

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/longops"
)

// primerEnvio — deja el job con un envío completo hecho y espera a que cambie
// el segundo, para que el siguiente snapshot no choque de nombre.
func primerEnvio(t *testing.T, r *Runner, j *Job) {
	t.Helper()
	if err := r.run(context.Background(), j); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
}

// #406: un fallo que no es divergencia (disco lleno, SSH cortado) no destruye
// el destino aunque el job tenga force_full.
func TestForceFullNoDestruyeElDestinoPorUnFalloPasajero(t *testing.T) {
	for _, msg := range []string{
		"cannot receive incremental stream: out of space",
		"Connection reset by peer\nwarning: cannot send 'tank/a@x': signal received",
	} {
		logFile, stateDir := fakeBin(t)
		r := newTestRunner(t)
		j := localJob()
		j.ForceFull = true
		primerEnvio(t, r, j)
		os.WriteFile(filepath.Join(stateDir, "fail_incr_msg"), []byte(msg), 0o644)
		err := r.run(context.Background(), j)
		if err == nil {
			t.Errorf("%q: la ejecución debería fallar", msg)
		}
		if l := readLog(t, logFile); strings.Contains(l, "zfs destroy -r bak/a") {
			t.Errorf("%q: force_full destruyó el destino por un fallo que no es divergencia", msg)
		}
	}
}

// #406: una recepción a medias en el destino se descarta con recv -A y el
// incremental se reintenta; el destino no se destruye.
func TestRecepcionAMediasSeAbortaYSeReintenta(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.ForceFull = true
	primerEnvio(t, r, j)
	os.WriteFile(filepath.Join(stateDir, "partial"), []byte("1"), 0o644)
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("debería recuperarse descartando lo parcial: %v", err)
	}
	l := readLog(t, logFile)
	if !strings.Contains(l, "zfs recv -A bak/a") {
		t.Errorf("no se descartó la recepción a medias:\n%s", l)
	}
	if strings.Contains(l, "zfs destroy -r bak/a") {
		t.Errorf("se destruyó el destino:\n%s", l)
	}
	if strings.Count(l, "send -v -i ") != 2 {
		t.Errorf("esperaba dos incrementales (fallido + reintento):\n%s", l)
	}
}

func TestCausaDeFallo(t *testing.T) {
	op := func(lines ...string) longops.Op { return longops.Op{Lines: lines, Error: "exit status 1"} }
	casos := []struct {
		nombre string
		op     longops.Op
		want   causaFallo
	}{
		{"base ausente", op("warning: cannot send 'tank/a@s': incremental source (tank/a#ezrepl-last-j1) does not exist"), fallaDivergencia},
		{"guid ausente", op("incremental source 0x1a2b no longer exists"), fallaDivergencia},
		{"no coincide, en dos líneas", op("cannot receive incremental stream: most recent snapshot of bak/a does not", "match incremental source"), fallaDivergencia},
		{"destino modificado", op("cannot receive incremental stream: destination bak/a has been modified", "since most recent snapshot"), fallaDivergencia},
		{"divergencia y luego broken pipe", op("cannot receive incremental stream: most recent snapshot of bak/a does not", "match incremental source", "warning: cannot send 'tank/a@s': Broken pipe"), fallaDivergencia},
		{"a medias", op(`cannot receive incremental stream: destination bak/a contains partially-complete state from "zfs receive -s".`), fallaParcial},
		{"sin espacio", op("cannot receive incremental stream: out of space"), fallaOtra},
		{"ssh cortado", op("Connection reset by peer", "warning: cannot send 'tank/a@s': Broken pipe"), fallaOtra},
		{"destino inexistente", op("cannot receive incremental stream: destination 'bak/a' does not exist"), fallaSinDestino},
		{"otro destino inexistente", op("cannot receive incremental stream: destination 'bak/ab' does not exist"), fallaOtra},
	}
	for _, c := range casos {
		if got := causaDeFallo(c.op, "bak/a"); got != c.want {
			t.Errorf("%s: %d, esperaba %d", c.nombre, got, c.want)
		}
	}
}
