package security

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMiddlewareCabecerasSeguridad (auditoría P3 #3): toda respuesta lleva
// las cabeceras de seguridad básicas, incluidas las del API y los estáticos.
func TestMiddlewareCabecerasSeguridad(t *testing.T) {
	h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/overview", nil))

	for _, want := range []string{
		"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy",
		"Permissions-Policy", "Strict-Transport-Security", "Content-Security-Policy",
	} {
		if got := rec.Header().Get(want); got == "" {
			t.Errorf("cabecera %s ausente en la respuesta", want)
		}
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("CSP sin default-src 'self': %q", csp)
	}
	// La CSP debe permitir el check de actualizaciones pasivo (releasecheck).
	if !strings.Contains(csp, "https://api.github.com") {
		t.Errorf("CSP sin connect-src api.github.com: %q", csp)
	}
	// El front embebe las fuentes (Space Grotesk/JetBrains Mono) como data:.
	if !strings.Contains(csp, "font-src 'self' data:") {
		t.Errorf("CSP sin font-src data: (rompe las fuentes embebidas): %q", csp)
	}
	// X-Content-Type-Options nosniff evita sniffing de tipos.
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, quiero nosniff", got)
	}
}

// TestCSPConGCOrigin (#103): el origen del tracker GoatCounter (solo demo
// pública) se añade a script-src y connect-src; sin env, la CSP base queda
// intacta.
func TestCSPConGCOrigin(t *testing.T) {
	t.Setenv("GC_ORIGIN", "https://stats.example")
	csp := cspValue()
	if !strings.Contains(csp, "script-src 'self' 'unsafe-inline' https://stats.example") {
		t.Errorf("CSP sin el origen en script-src: %q", csp)
	}
	if !strings.Contains(csp, "connect-src 'self' https://api.github.com https://stats.example") {
		t.Errorf("CSP sin el origen en connect-src: %q", csp)
	}

	t.Setenv("GC_ORIGIN", "")
	csp = cspValue()
	if strings.Contains(csp, "stats.example") {
		t.Errorf("la CSP base no debe mencionar el origen del tracker: %q", csp)
	}
	if !strings.Contains(csp, "connect-src 'self' https://api.github.com") {
		t.Errorf("CSP base rota: %q", csp)
	}
}

// TestEmbedOrigin (#172): con EASYZFS_EMBED_ORIGIN la CSP lleva frame-ancestors
// para esos orígenes y no se envía X-Frame-Options (DENY impediría el embebido
// aunque la CSP lo permita). Sin la variable, o con un valor que no es una
// lista de orígenes http(s) válidos, el embebido se sigue denegando.
func TestEmbedOrigin(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string // sufijo esperado de la CSP, "" = sin frame-ancestors
	}{
		{"sin variable", "", ""},
		{"un origen", "https://panel.example", "; frame-ancestors https://panel.example"},
		{"origen con puerto", "http://nas.local:8080", "; frame-ancestors http://nas.local:8080"},
		{"varios orígenes", "https://a.example https://b.example", "; frame-ancestors https://a.example https://b.example"},
		{"sin esquema", "panel.example", ""},
		{"con ruta", "https://panel.example/app", ""},
		{"esquema distinto de http(s)", "ftp://panel.example", ""},
		{"con usuario", "https://user@panel.example", ""},
		{"un origen inválido entre varios", "https://a.example b.example", ""},
		{"caracteres ajenos al host", "https://a.example;script-src-evil", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("EASYZFS_EMBED_ORIGIN", c.value)
			h := Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))

			csp := rec.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "default-src 'self'") {
				t.Errorf("CSP base rota: %q", csp)
			}
			if c.want == "" {
				if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
					t.Errorf("X-Frame-Options = %q, quiero DENY", got)
				}
				if strings.Contains(csp, "frame-ancestors") {
					t.Errorf("CSP con frame-ancestors sin origen válido: %q", csp)
				}
				return
			}
			if got := rec.Header().Get("X-Frame-Options"); got != "" {
				t.Errorf("X-Frame-Options = %q, quiero que no se envíe", got)
			}
			if !strings.HasSuffix(csp, c.want) {
				t.Errorf("CSP = %q\nesperaba que terminase en %q", csp, c.want)
			}
			// Sin el separador la directiva no existe: el token y el origen se
			// leen como fuentes de la directiva anterior, así que no se
			// restringe a nadie aunque X-Frame-Options ya se haya retirado
			// (issue #183). Comprobar el ";" y que connect-src queda limpio.
			if !strings.Contains(csp, "; frame-ancestors ") {
				t.Errorf("frame-ancestors no es una directiva propia: %q", csp)
			}
			for _, d := range strings.Split(csp, ";") {
				d = strings.TrimSpace(d)
				if !strings.HasPrefix(d, "frame-ancestors ") && strings.Contains(d, "frame-ancestors") {
					t.Errorf("frame-ancestors colado en otra directiva: %q", d)
				}
				if strings.HasPrefix(d, "connect-src ") && strings.Contains(d, c.value) {
					t.Errorf("el origen de embebido se cuela en connect-src: %q", d)
				}
			}
		})
	}
}
