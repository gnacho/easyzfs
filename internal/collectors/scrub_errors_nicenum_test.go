// scrub_errors_nicenum_test.go — el recuento de errores del scrub llega
// abreviado a partir de 1024 (#458).
package collectors

import (
	"os"
	"strings"
	"testing"

	"easyzfs/internal/model"
)

// zpool status --json formatea scan_stats.errors con ZFS_NICENUM_1024: exacto
// por debajo de 1024 y "1.02K" por encima. Leído como entero daba 0, y un
// scrub con miles de errores se pintaba limpio y no levantaba scrub_errors.
func TestErroresDelScrubAbreviadosNoSeLeenComoCero(t *testing.T) {
	base, err := os.ReadFile("testdata/zpool_status_scrub_finished.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		valor string
		min   int64
		max   int64
	}{
		{"0", 0, 0},
		{"37", 37, 37},
		{"1023", 1023, 1023},
		{"1.02K", 1024, 1100},
		{"3.50M", 3 << 20, 4 << 20},
	} {
		out := strings.Replace(string(base), `"errors": "0"`, `"errors": "`+tc.valor+`"`, 1)
		if out == string(base) && tc.valor != "0" {
			t.Fatal("la fixture no tiene \"errors\": \"0\"")
		}
		c := &ZpoolCollector{}
		p := model.Pool{Name: "rpool"}
		if !c.parseStatusJSON([]byte(out), &p) {
			t.Fatalf("%s: parseStatusJSON no reconoció la salida", tc.valor)
		}
		if p.Scrub.Errors < tc.min || p.Scrub.Errors > tc.max {
			t.Errorf("errors %q leído como %d, esperaba entre %d y %d", tc.valor, p.Scrub.Errors, tc.min, tc.max)
		}
	}
}
