// expand_byid_test.go — la expansión RAID-Z añade el disco por su ruta
// by-id, como crear, añadir vdev y sustituir (#470).
package httpapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/model"
)

func TestExpandUsaLaRutaByID(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	bins := map[string]string{
		"zpool": "#!/bin/sh\necho \"$@\" > " + argsFile + "\n",
		"sudo":  "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n",
	}
	for name, body := range bins {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	s := setupLoteD(t, true)
	s.cfg.Mock = false
	s.disks = fakeDiskCache{disks: []model.Disk{
		{Dev: "sdb", Pool: "tank"},
		{Dev: "sde", ByID: "ata-NUEVO_123"},
	}}
	rec := postExpand(t, s, "tank", `{"vdev":"raidz2-0","disk":"sde","confirm":"tank"}`)
	if rec.Code != 202 {
		t.Fatalf("expand: code=%d body=%s, esperaba 202", rec.Code, rec.Body)
	}
	got, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("zpool no se ejecutó: %v", err)
	}
	if want := "attach tank raidz2-0 /dev/disk/by-id/ata-NUEVO_123"; strings.TrimSpace(string(got)) != want {
		t.Errorf("argv = %q, esperaba %q", strings.TrimSpace(string(got)), want)
	}
}
