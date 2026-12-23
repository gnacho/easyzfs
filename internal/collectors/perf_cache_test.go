// perf_cache_test.go — un fallo de zpool iostat conserva el último
// rendimiento por pool (#466).
package collectors

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"easyzfs/internal/executil"
)

func TestIostatFallidoConservaLaCacheAnterior(t *testing.T) {
	dir := t.TempDir()
	flag := filepath.Join(dir, "falla")
	script := "#!/bin/sh\nif [ -e " + flag + " ]; then echo boom >&2; exit 1; fi\n" +
		"printf 'tank\\t100\\t200\\t1\\t2\\t3000\\t4000\\n'\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	executil.SetSudoForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(false) })
	old := arcstatsPath
	arcstatsPath = filepath.Join(dir, "no-existe")
	t.Cleanup(func() { arcstatsPath = old })

	c := NewPerfCollector()
	ctx := context.Background()
	c.collect(ctx)
	if p := c.Performance().Pools; len(p) != 1 || p[0].ReadBps != 3000 {
		t.Fatalf("primera pasada: pools=%+v, esperaba tank con 3000 B/s de lectura", p)
	}
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	c.collect(ctx)
	if p := c.Performance().Pools; len(p) != 1 || p[0].WriteBps != 4000 {
		t.Errorf("iostat fallido: pools=%+v, esperaba conservar tank de la pasada anterior", p)
	}
}
