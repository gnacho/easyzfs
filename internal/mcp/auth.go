package mcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"easyzfs/internal/apikeys"
	"easyzfs/internal/ratelimit"
)

// Handler devuelve el handler HTTP de /mcp: rate limit por IP -> auth Bearer
// por API key -> servidor MCP streamable-HTTP. La cadena va en este orden para
// que el brute-force de claves tambien quede limitado.
//
// SOLO acepta API keys de solo lectura (internal/apikeys): nunca la cookie de
// sesion, para no mezclar superficies CSRF con clientes AI. Las claves ez_...
// ya son read-only por diseno, igual que los tools de esta primera tanda.
func (s *Server) Handler(keys *apikeys.Store) http.Handler {
	// Sin key store el endpoint NO se sirve sin auth: fail-closed (main solo
	// construye el MCP con el store existente, pero la defensa va aqui, en la
	// ultima capa antes del handler).
	if keys == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"mcp_auth_unavailable"}`))
		})
	}
	return rateLimit(s.ratePerMin, bearerOnly(keys, http.Handler(s.http)))
}

// bearerOnly exige Authorization: Bearer <api key> valida. Sin clave, con
// clave mal formada o invalida -> 401 {error: unauthorized}.
func bearerOnly(keys *apikeys.Store, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := bearerToken(r)
		if raw == "" {
			unauthorized(w)
			return
		}
		if _, ok := keys.Validate(r.Context(), raw); !ok {
			unauthorized(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
}

func bearerToken(r *http.Request) string {
	v := r.Header.Get("Authorization")
	if !strings.HasPrefix(v, "Bearer ") {
		return ""
	}
	return strings.TrimPrefix(v, "Bearer ")
}

// rateLimit limita /mcp por IP con el limitador comun (ventana deslizante y
// purga de claves vencidas). Antes tenia el suyo con ventana fija, que dejaba
// pasar casi el doble del limite colocando los intentos en la frontera, y que no
// olvidaba una IP jamas (#320).
func rateLimit(perMin int, next http.Handler) http.Handler {
	lim := ratelimit.New(perMin, time.Minute)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !lim.Allow(ratelimit.HostOf(r.RemoteAddr)) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "rate_limited"})
			return
		}
		next.ServeHTTP(w, r)
	})
}
