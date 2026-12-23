// resilver_done_text_test.go — la vía de texto lee los errores y la fecha de
// un resilver terminado (#460).
package collectors

import (
	"strings"
	"testing"

	"easyzfs/internal/model"
)

const statusResilverDoneTpl = `  pool: tank
 state: ONLINE
  scan: SCANLINE
config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0
	  mirror-0  ONLINE       0     0     0
	    sda     ONLINE       0     0     0
	    sdb     ONLINE       0     0     0

errors: No known data errors
`

// Formatos de print_scan_scrub_resilver_status y del rebuild secuencial
// (zpool_main.c). Sin --json (OpenZFS < 2.3) esta es la vía principal.
func TestResilverTerminadoEnTextoTraeErroresYFecha(t *testing.T) {
	for _, tc := range []struct {
		linea  string
		kind   string
		errors int64
	}{
		{"resilvered 1.20T in 03:04:05 with 3 errors on Sun Dec 13 00:24:34 2026", "resilver", 3},
		{"resilvered (mirror-0) 1.20T in 03:04:05 with 2 errors on Sun Dec 13 00:24:34 2026", "resilver", 2},
		{"scrub repaired 0B in 00:12:03 with 5 errors on Sun Dec 13 00:24:34 2026", "scrub", 5},
		{"thorough scrub repaired 0B in 00:12:03 with 1 errors on Sun Dec 13 00:24:34 2026", "scrub", 1},
	} {
		c := &ZpoolCollector{}
		p := &model.Pool{Name: "tank"}
		c.parseStatusText(strings.Replace(statusResilverDoneTpl, "SCANLINE", tc.linea, 1), p)
		if p.Scrub.State != "done" || p.Scrub.Kind != tc.kind {
			t.Errorf("%q: state=%q kind=%q, esperaba done/%s", tc.linea, p.Scrub.State, p.Scrub.Kind, tc.kind)
		}
		if p.Scrub.Errors != tc.errors {
			t.Errorf("%q: errors=%d, esperaba %d", tc.linea, p.Scrub.Errors, tc.errors)
		}
		if p.Scrub.Ts.IsZero() || p.Scrub.Ts.Year() != 2026 {
			t.Errorf("%q: ts=%v, esperaba la fecha de la línea", tc.linea, p.Scrub.Ts)
		}
	}
}
