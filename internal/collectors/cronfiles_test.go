package collectors

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// cronDir — /etc/cron.d falso con lo que se encuentra en hosts reales: el
// original, la copia que dejaban las versiones anteriores a #291, restos de
// dpkg/rpm y backups de editor.
func cronDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{
		"zfsutils-linux", "zfsutils-linux.easyzfs-bak", "sysstat",
		"foo.dpkg-dist", "bar.rpmnew", ".placeholder", "baz~", "e2scrub_all",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("0 0 * * * root true\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func bases(paths []string) string {
	out := []string{}
	for _, p := range paths {
		out = append(out, filepath.Base(p))
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// #430: en Debian, cron ignora cualquier nombre con punto: la copia
// .easyzfs-bak no se ejecuta y no puede salir como tarea (duplicaba el scrub y
// el TRIM en la vista de un host de producción).
func TestListCronFilesDebian(t *testing.T) {
	dir := cronDir(t)
	got := bases(listCronFiles(filepath.Join(dir, "no-crontab"), dir, true))
	if want := "e2scrub_all,sysstat,zfsutils-linux"; got != want {
		t.Fatalf("Debian: %s, want %s", got, want)
	}
}

// #430: cronie sí ejecuta la copia .easyzfs-bak y los .dpkg-dist, así que se
// siguen viendo. Solo se descartan los nombres de not_a_crontab.
func TestListCronFilesCronie(t *testing.T) {
	dir := cronDir(t)
	got := bases(listCronFiles(filepath.Join(dir, "no-crontab"), dir, false))
	if want := "e2scrub_all,foo.dpkg-dist,sysstat,zfsutils-linux,zfsutils-linux.easyzfs-bak"; got != want {
		t.Fatalf("cronie: %s, want %s", got, want)
	}
}

// #430: run-parts (cron.daily y compañía) solo ejecuta ficheros con +x y nombre
// válido.
func TestRunPartsRuns(t *testing.T) {
	dir := t.TempDir()
	mk := func(n string, mode os.FileMode) string {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cases := []struct {
		path   string
		debian bool
		want   bool
	}{
		{mk("man-db", 0o755), true, true},
		{mk("sin-x", 0o644), true, false},
		{mk("dpkg.dpkg-old", 0o755), true, false},
		{mk("dpkg.dpkg-old2", 0o755), false, true},
		{mk(".placeholder", 0o755), false, false},
	}
	for _, c := range cases {
		if got := runPartsRuns(c.path, c.debian); got != c.want {
			t.Errorf("runPartsRuns(%s, debian=%v) = %v, want %v", filepath.Base(c.path), c.debian, got, c.want)
		}
	}
}
