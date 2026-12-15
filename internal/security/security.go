// Package security — cabeceras de seguridad HTTP obligatorias (middleware
// global). Patrón de NetPulse (server-go/internal/security): mismas cabeceras
// en TODAS las respuestas. La CSP permite el check de actualizaciones pasivo
// contra api.github.com (web/src/ui/releasecheck.ts). GC_ORIGIN (solo demo
// pública, issue #103) añade un origen extra (GoatCounter) a script-src y
// connect-src; las instalaciones normales no lo definen y la CSP queda intacta.
// EASYZFS_EMBED_ORIGIN (issue #172) añade frame-ancestors para los orígenes
// indicados y retira X-Frame-Options, para poder embeber la interfaz en un panel
// externo. Sin la variable el embebido se sigue denegando.
package security

import (
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
)

// cspValue construye la CSP. Lee GC_ORIGIN en cada llamada para que los tests
// puedan ejercitar ambos caminos; en producción el env no cambia tras arrancar.
func cspValue() string {
	v := "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; font-src 'self' data:; connect-src 'self' https://api.github.com"
	if o := os.Getenv("GC_ORIGIN"); o != "" {
		v = strings.Replace(v, "script-src 'self' 'unsafe-inline'", "script-src 'self' 'unsafe-inline' "+o, 1)
		v = strings.Replace(v, "connect-src 'self' https://api.github.com", "connect-src 'self' https://api.github.com "+o, 1)
	}
	return v
}

// Headers es la lista de cabeceras de seguridad aplicadas a toda respuesta.
// La CSP y X-Frame-Options se fijan por petición en el middleware porque
// dependen del entorno; el resto son constantes.
var Headers = []struct{ K, V string }{
	{"X-Content-Type-Options", "nosniff"},
	{"Referrer-Policy", "strict-origin-when-cross-origin"},
	{"Permissions-Policy", "geolocation=(), microphone=(), camera=()"},
	{"Strict-Transport-Security", "max-age=31536000; includeSubDomains"},
}

// originHostRe acepta un nombre de host (o IPv4) con puerto opcional, o una
// IPv6 entre corchetes con puerto opcional. Nada más: el valor acaba en una
// cabecera CSP y no debe poder introducir directivas.
var originHostRe = regexp.MustCompile(`^(?:[A-Za-z0-9.-]+|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$`)

// parseOrigin valida un origen http(s) sin ruta, consulta ni usuario y lo
// devuelve normalizado como esquema://host[:puerto].
func parseOrigin(s string) (string, bool) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !originHostRe.MatchString(u.Host) {
		return "", false
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" ||
		(u.Path != "" && u.Path != "/") {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}

// embedOrigins devuelve los orígenes a los que se permite embeber la interfaz
// (EASYZFS_EMBED_ORIGIN, uno o varios separados por espacios). Lee el env en
// cada llamada, igual que cspValue. Si algún valor no es un origen válido se
// ignora la variable entera y el embebido se sigue denegando.
func embedOrigins() []string {
	fields := strings.Fields(os.Getenv("EASYZFS_EMBED_ORIGIN"))
	origins := make([]string, 0, len(fields))
	for _, f := range fields {
		o, ok := parseOrigin(f)
		if !ok {
			return nil
		}
		origins = append(origins, o)
	}
	return origins
}

// Middleware aplica los headers a todas las respuestas.
func Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range Headers {
			w.Header().Set(h.K, h.V)
		}
		csp := cspValue()
		// X-Frame-Options: DENY impide el embebido aunque la CSP lo permita,
		// así que solo se envía cuando no hay orígenes permitidos.
		if os.Getenv("EASYZFS_BASE_PATH") != "" {
			// Modo integrado (ProxMenux, #188): la app se muestra dentro del
			// Monitor (mismo origen), así que solo 'self' puede embeberla.
			csp += "; frame-ancestors 'self'"
		} else if origins := embedOrigins(); len(origins) > 0 {
			// El separador es obligatorio: sin el ";" la directiva no existe y
			// tanto el token como el origen se leen como fuentes de la última
			// directiva (connect-src), así que no se restringe a nadie mientras
			// X-Frame-Options ya se ha retirado (issue #183).
			csp += "; frame-ancestors " + strings.Join(origins, " ")
		} else {
			w.Header().Set("X-Frame-Options", "DENY")
		}
		w.Header().Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}
