package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #428: exportar no deja abierto el temporal. Se mira /proc/self/fd porque el
// fichero ya está desenlazado y en el directorio no se ve.
func TestBackupDownloadCierraElTemporal(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("sin /proc/self/fd")
	}
	t.Setenv("TMPDIR", t.TempDir())
	h, cookie, _, _ := servidorImport(t)
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest("GET", "/api/backup/download", nil)
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "SQLite format 3") {
			t.Fatalf("descarga %d: código %d, cuerpo de %d bytes", i, w.Code, w.Body.Len())
		}
	}
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	abiertos := 0
	for _, fd := range fds {
		dst, err := os.Readlink(filepath.Join("/proc/self/fd", fd.Name()))
		if err == nil && strings.Contains(dst, "easyzfs-export-") {
			abiertos++
			t.Logf("fd %s -> %s", fd.Name(), dst)
		}
	}
	if abiertos != 0 {
		t.Fatalf("%d descriptores del temporal de exportación siguen abiertos", abiertos)
	}
}
