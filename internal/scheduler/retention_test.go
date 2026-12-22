// retention_test.go — cota y unidades de la retención (issue #225).
package scheduler

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// La duración nunca puede salir negativa: si sale, 'time.Now().Add(-dur)' se
// va al FUTURO y SnapshotPrune borra todos los snapshots automáticos del
// dataset y de su árbol. Antes de la cota, '293y' ya desbordaba.
func TestParseRetentionNeverNegative(t *testing.T) {
	for _, s := range []string{
		"292y", "293y", "300y", "1000y", "9999999999y",
		"3558m", "3559m", "106751d", "106752d", "2147483647d",
	} {
		d, err := ParseRetention(s)
		if err != nil {
			continue // rechazada por la cota: correcto
		}
		if d <= 0 {
			t.Errorf("ParseRetention(%q) = %v, una duración no positiva pone el corte en el futuro", s, d)
		}
		if cutoff := time.Now().Add(-d); cutoff.After(time.Now()) {
			t.Errorf("ParseRetention(%q): corte en %v, por delante de ahora", s, cutoff)
		}
	}
}

// La cota se aplica, y justo por debajo sigue aceptando.
func TestParseRetentionBounds(t *testing.T) {
	for _, s := range []string{"36500d", "100y", "1216m", "5214w"} {
		if _, err := ParseRetention(s); err != nil {
			t.Errorf("ParseRetention(%q) rechazada y debería caber: %v", s, err)
		}
	}
	for _, s := range []string{"36501d", "101y", "1217m", "5215w", "0d", "-5d", "d", "7", "7x", ""} {
		if _, err := ParseRetention(s); err == nil {
			t.Errorf("ParseRetention(%q) aceptada y debería rechazarse", s)
		}
	}
}

func TestParseRetentionUnits(t *testing.T) {
	want := map[string]time.Duration{
		"7d":  7 * 24 * time.Hour,
		"1w":  7 * 24 * time.Hour,
		"2w":  14 * 24 * time.Hour,
		"1m":  30 * 24 * time.Hour,
		"3m":  90 * 24 * time.Hour,
		"1y":  365 * 24 * time.Hour,
		"10y": 3650 * 24 * time.Hour,
	}
	for s, w := range want {
		got, err := ParseRetention(s)
		if err != nil {
			t.Errorf("ParseRetention(%q): %v", s, err)
			continue
		}
		if got != w {
			t.Errorf("ParseRetention(%q) = %v, se esperaba %v", s, got, w)
		}
	}
}

// Las retenciones declaradas como válidas lo son de verdad.
func TestValidRetentionsParse(t *testing.T) {
	for _, s := range ValidRetentions {
		if _, err := ParseRetention(s); err != nil {
			t.Errorf("ValidRetentions contiene %q, que el parser rechaza: %v", s, err)
		}
	}
}

// EL TEST QUE FALTABA: cruza las dos orillas. El desplegable de tareas ofrecía
// '1w' y el parser solo aceptaba d|m|y, así que elegir "1 semana" devolvía 400
// y ningún test lo veía porque cada lado se probaba por separado.
//
// Si el <select> se mueve de sitio este test FALLA en vez de callarse, que es
// justo lo que debe hacer: el contrato sigue existiendo aunque cambie el
// fichero.
func TestFrontendRetentionOptionsAreAccepted(t *testing.T) {
	root := filepath.Join("..", "..", "web", "src")
	reSelect := regexp.MustCompile(`(?s)<select id="sch-ret".*?</select>`)
	reOption := regexp.MustCompile(`<option value="([^"]+)"`)

	var options []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".tsx") {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, block := range reSelect.FindAllString(string(b), -1) {
			for _, m := range reOption.FindAllStringSubmatch(block, -1) {
				options = append(options, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("recorriendo %s: %v", root, err)
	}
	if len(options) == 0 {
		t.Fatalf("no se encontró ningún <select id=\"sch-ret\"> en %s: "+
			"si el desplegable de retención se ha movido, apunta este test al sitio nuevo", root)
	}
	for _, opt := range options {
		if _, err := ParseRetention(opt); err != nil {
			t.Errorf("el desplegable ofrece %q y el backend lo rechaza con 400: %v", opt, err)
		}
	}
}
