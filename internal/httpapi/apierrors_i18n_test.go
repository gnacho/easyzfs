package httpapi

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// #222: los mensajes de error salen en castellano y la UI los traduce en
// web/src/ui/apiErrors.ts. Este test falla si se añade un writeErr (o un
// Err* de dominio, o un mensaje de validateChannel) sin su traducción, que es
// justo como se llegó a 63 códigos sin traducir.
func TestErroresDeLaAPITienenTraduccion(t *testing.T) {
	front, err := os.ReadFile("../../web/src/ui/apiErrors.ts")
	if err != nil {
		t.Fatal(err)
	}
	ts := string(front)
	tieneFrase := func(s string) bool { return strings.Contains(ts, strconv.Quote(s)) }
	tieneCodigo := func(c string) bool { return regexp.MustCompile(`(?m)^\s+` + c + `: "`).MatchString(ts) }

	reWrite := regexp.MustCompile(`writeErr\(w,\s*[^,]+,\s*"([a-z_]+)",\s*("(?:[^"\\]|\\.)*")?(\s*\+)?`)
	reChan := regexp.MustCompile(`return ("(?:[^"\\]|\\.)+"), "([a-z_]+)"`)
	files, _ := filepath.Glob("*.go")
	var faltan []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range reWrite.FindAllStringSubmatch(string(src), -1) {
			code := m[1]
			if code == "unauthorized" || code == "forbidden" || code == "confirm_required" {
				continue // 401/403 ya traducidos por estado; confirm_required va por PATTERNS
			}
			if !tieneCodigo(code) {
				faltan = append(faltan, f+": código "+code)
			}
			if m[2] != "" && m[3] == "" { // con +, es un prefijo: va por PATTERNS
				msg, err := strconv.Unquote(m[2])
				if err == nil && !tieneFrase(msg) {
					faltan = append(faltan, f+": frase "+strconv.Quote(msg))
				}
			}
		}
		for _, m := range reChan.FindAllStringSubmatch(string(src), -1) {
			msg, err := strconv.Unquote(m[1])
			if err == nil && !tieneFrase(msg) {
				faltan = append(faltan, f+": frase "+strconv.Quote(msg))
			}
			if !tieneCodigo(m[2]) {
				faltan = append(faltan, f+": código "+m[2])
			}
		}
	}
	reErr := regexp.MustCompile(`Err[A-Za-z]+\s*=\s*errors\.New\(("(?:[^"\\]|\\.)*")\)`)
	for _, f := range []string{"../users/users.go", "../actions/actions.go", "../longops/longops.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range reErr.FindAllStringSubmatch(string(src), -1) {
			if msg, err := strconv.Unquote(m[1]); err == nil && !tieneFrase(msg) {
				faltan = append(faltan, f+": frase "+strconv.Quote(msg))
			}
		}
	}
	if len(faltan) > 0 {
		t.Fatalf("sin traducción en web/src/ui/apiErrors.ts (%d):\n%s", len(faltan), strings.Join(faltan, "\n"))
	}
}
