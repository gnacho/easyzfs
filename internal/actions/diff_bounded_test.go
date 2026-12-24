package actions

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadDiffParaEnElTope(t *testing.T) {
	line := "1700000000.000000000\tM\tF\t/tank/a\n"
	got, truncated, err := readDiff(strings.NewReader(strings.Repeat(line, 5)), 3)
	if err != nil || !truncated || len(got) != 3 {
		t.Fatalf("5 líneas, tope 3: %d entradas, truncated=%v, err=%v", len(got), truncated, err)
	}
	got, truncated, err = readDiff(strings.NewReader(strings.Repeat(line, 3)), 3)
	if err != nil || truncated || len(got) != 3 {
		t.Fatalf("3 líneas, tope 3: %d entradas, truncated=%v, err=%v", len(got), truncated, err)
	}
}

// zfsFalso - un 'zfs' en el PATH (con el sudo falso de newTestService).
func zfsFalso(t *testing.T, body string) *Service {
	t.Helper()
	svc, _ := newTestService(t)
	dir := strings.SplitN(os.Getenv("PATH"), string(os.PathListSeparator), 2)[0]
	if err := os.WriteFile(filepath.Join(dir, "zfs"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return svc
}

// #375: con una salida sin fin, SnapshotDiff para en el tope, corta el
// proceso y lo dice, en vez de acumularlo todo hasta el timeout.
func TestSnapshotDiffConSalidaEnormeParaEnElTope(t *testing.T) {
	svc := zfsFalso(t, "while :; do printf '1700000000.000000000\\tM\\tF\\t/tank/fichero\\n'; done\n")
	start := time.Now()
	got, truncated, err := svc.SnapshotDiff(context.Background(), "tank@a", "tank@b")
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(got) != DiffMaxEntries {
		t.Fatalf("%d entradas, truncated=%v; esperaba %d y true", len(got), truncated, DiffMaxEntries)
	}
	if d := time.Since(start); d > 15*time.Second {
		t.Fatalf("tardó %s: el proceso no se cortó al llegar al tope", d)
	}
}

func TestSnapshotDiffDevuelveElErrorDeZfs(t *testing.T) {
	svc := zfsFalso(t, "echo \"cannot open 'tank@b': dataset does not exist\" >&2\nexit 1\n")
	_, _, err := svc.SnapshotDiff(context.Background(), "tank@a", "tank@b")
	if err == nil || !strings.Contains(err.Error(), "dataset does not exist") {
		t.Fatalf("error: %v", err)
	}
}

func TestSnapshotDiffPequenoNoSeTrunca(t *testing.T) {
	svc := zfsFalso(t, "printf '1700000000.000000000\\t+\\tF\\t/tank/nuevo\\n'\n")
	got, truncated, err := svc.SnapshotDiff(context.Background(), "tank@a", "tank@b")
	if err != nil || truncated || len(got) != 1 || got[0].Path != "/tank/nuevo" {
		t.Fatalf("got %+v truncated=%v err=%v", got, truncated, err)
	}
}

// Una línea de más de 1 MiB corta la lectura: hay que cortar también el
// proceso y devolver el error de lectura, no esperar al timeout de 30 s.
func TestSnapshotDiffConLineaGiganteNoEsperaAlTimeout(t *testing.T) {
	svc := zfsFalso(t, "head -c 2000000 /dev/zero | tr '\\\\0' a; printf '\\\\n'; while :; do printf 'x\\\\n'; done\n")
	start := time.Now()
	_, _, err := svc.SnapshotDiff(context.Background(), "tank@a", "tank@b")
	if err == nil || !strings.Contains(err.Error(), "too long") {
		t.Fatalf("error: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("tardó %s", d)
	}
}
