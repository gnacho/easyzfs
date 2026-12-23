package notifier

import (
	"strings"
	"testing"
	"time"
)

// #348: la parte text/plain del correo se renderizaba con html/template y salía
// con entidades HTML. Lo que hay que vigilar son las DOS mitades a la vez: que
// el texto plano no lleve entidades y que el HTML siga escapado. Arreglar una
// rompiendo la otra (pasar todo a text/template) sería cambiar un correo feo
// por una inyección de marcado.
func TestTextoPlanoSinEntidadesYHTMLEscapado(t *testing.T) {
	const titulo = `cannot open 'tank' & pool <degradado>`
	const resumen = `El pool "tank" no responde`
	for _, lang := range []string{"es", "en"} {
		a := Alert{Level: "crit", Source: "zed", Target: "tank/datos", Timestamp: time.Now()}
		html, texto, err := render(lang, a, titulo, resumen)
		if err != nil {
			t.Fatalf("[%s] render: %v", lang, err)
		}
		if !strings.Contains(texto, titulo) || !strings.Contains(texto, resumen) {
			t.Errorf("[%s] el texto plano no contiene el título/resumen tal cual:\n%s", lang, texto)
		}
		for _, ent := range []string{"&amp;", "&#39;", "&#34;", "&lt;", "&gt;", "&quot;"} {
			if strings.Contains(texto, ent) {
				t.Errorf("[%s] el texto plano contiene la entidad HTML %q", lang, ent)
			}
		}
		if strings.Contains(html, "<degradado>") {
			t.Errorf("[%s] el HTML contiene marcado sin escapar del título: inyección", lang)
		}
		if !strings.Contains(html, "&lt;degradado&gt;") {
			t.Errorf("[%s] el HTML no escapa el título como se esperaba", lang)
		}
	}
}
