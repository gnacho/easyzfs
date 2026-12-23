// catalogo_test.go — paridad del catálogo de notificaciones. Un kind que
// exista solo en un idioma cae al fallback 'generic' ("Tienes una alerta
// nueva") para quien tenga el otro, sin que nada lo avise.
package push

import (
	"regexp"
	"strings"
	"testing"
)

var phRe = regexp.MustCompile(`\{([a-z_]+)\}`)

func placeholders(s string) map[string]bool {
	out := map[string]bool{}
	for _, m := range phRe.FindAllStringSubmatch(s, -1) {
		out[m[1]] = true
	}
	return out
}

func TestCatalogoParidad(t *testing.T) {
	es, en := catalogo["es"], catalogo["en"]
	if len(es) == 0 || len(en) == 0 {
		t.Fatal("catálogo vacío")
	}
	for kind := range es {
		if _, ok := en[kind]; !ok {
			t.Errorf("%q está en ES y no en EN", kind)
		}
	}
	for kind := range en {
		if _, ok := es[kind]; !ok {
			t.Errorf("%q está en EN y no en ES", kind)
		}
	}
	// Las variables tienen que ser las mismas en los dos idiomas: un {pool}
	// que falte en una traducción deja el texto sin el dato.
	for kind, e := range es {
		n, ok := en[kind]
		if !ok {
			continue
		}
		pe, pn := placeholders(e.body), placeholders(n.body)
		for k := range pe {
			if !pn[k] {
				t.Errorf("%q: {%s} está en el cuerpo ES y no en el EN", kind, k)
			}
		}
		for k := range pn {
			if !pe[k] {
				t.Errorf("%q: {%s} está en el cuerpo EN y no en el ES", kind, k)
			}
		}
		if strings.TrimSpace(e.title) == "" || strings.TrimSpace(n.title) == "" {
			t.Errorf("%q: título vacío", kind)
		}
	}
}

// Los tipos configurables por el usuario tienen que estar en el catálogo: son
// los que la UI de Ajustes ofrece desactivar.
func TestTiposConfigurablesTienenTextos(t *testing.T) {
	// Un grupo (#454) no se compone nunca: lo que se envía son sus kinds.
	for _, tipo := range Tipos {
		for _, kind := range KindsDe(tipo) {
			for _, lang := range []string{"es", "en"} {
				if _, ok := catalogo[lang][kind]; !ok {
					t.Errorf("kind %q (tipo configurable %q) sin textos en %q", kind, tipo, lang)
				}
			}
		}
	}
}
