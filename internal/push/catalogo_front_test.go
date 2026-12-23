// catalogo_front_test.go — paridad entre el catálogo de tipos del backend y el
// del frontend. La API devuelve una preferencia por cada entrada de Tipos y
// Ajustes las pinta TODAS, así que un tipo que falte en el lado del cliente
// sale como un interruptor sin nombre y sin ariaLabel (#273). El Record de
// TypeScript no lo caza: es exhaustivo sobre la unión, y la unión es
// justamente lo que se queda desactualizado.
package push

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func leerFront(t *testing.T, rel string) string {
	t.Helper()
	p := filepath.Join("..", "..", "web", "src", rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("no se puede leer %s: %v", p, err)
	}
	return string(b)
}

var (
	unionRe = regexp.MustCompile(`export type PushAlertTipo =([^;]+);`)
	litRe   = regexp.MustCompile(`'([a-z_]+)'`)
	labelRe = regexp.MustCompile(`(?s)const TIPO_LABEL: Record<PushAlertTipo, I18nKey> = \{(.*?)\n\};`)
	entryRe = regexp.MustCompile(`([a-z_]+):\s*'([a-z_0-9]+)'`)
)

func TestTiposCasanConElFrontend(t *testing.T) {
	// 1) La unión PushAlertTipo tiene exactamente los mismos tipos que Tipos.
	m := unionRe.FindStringSubmatch(leerFront(t, "data/types.ts"))
	if m == nil {
		t.Fatal("no se encuentra la declaración de PushAlertTipo en data/types.ts")
	}
	union := map[string]bool{}
	for _, l := range litRe.FindAllStringSubmatch(m[1], -1) {
		union[l[1]] = true
	}
	if len(union) == 0 {
		t.Fatal("unión PushAlertTipo vacía")
	}
	back := map[string]bool{}
	for _, tipo := range Tipos {
		back[tipo] = true
		if !union[tipo] {
			t.Errorf("tipo %q está en push.Tipos y no en PushAlertTipo: Ajustes lo pintaría sin etiqueta", tipo)
		}
	}
	for tipo := range union {
		if !back[tipo] {
			t.Errorf("tipo %q está en PushAlertTipo y no en push.Tipos: la API nunca lo devuelve", tipo)
		}
	}

	// 2) Cada tipo tiene entrada en TIPO_LABEL y su clave existe en los dos
	// idiomas del diccionario del frontend.
	lm := labelRe.FindStringSubmatch(leerFront(t, "views/Settings.tsx"))
	if lm == nil {
		t.Fatal("no se encuentra TIPO_LABEL en views/Settings.tsx")
	}
	labels := map[string]string{}
	for _, e := range entryRe.FindAllStringSubmatch(lm[1], -1) {
		labels[e[1]] = e[2]
	}
	i18n := leerFront(t, "ui/i18n.ts")
	for _, tipo := range Tipos {
		clave, ok := labels[tipo]
		if !ok {
			t.Errorf("tipo %q sin entrada en TIPO_LABEL", tipo)
			continue
		}
		// Dos apariciones: una por diccionario (ES y EN).
		if n := regexp.MustCompile(`\n  `+regexp.QuoteMeta(clave)+`:`).FindAllStringIndex(i18n, -1); len(n) != 2 {
			t.Errorf("clave i18n %q de %q aparece %d veces en ui/i18n.ts, esperaba 2 (ES y EN)", clave, tipo, len(n))
		}
	}
}
