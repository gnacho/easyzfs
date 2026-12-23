// Package ratelimit — límite de peticiones por clave (IP, o IP+usuario) con
// ventana deslizante.
//
// Existe porque había dos implementaciones con propiedades distintas: la de
// `/api` con ventana deslizante y la de `/mcp` con ventana fija, que dejaba
// pasar casi el doble de su límite colocando los intentos en la frontera (19
// medidos con el límite en 10/min), y ninguna de las dos olvidaba una IP jamás:
// 112 bytes por dirección distinta retenidos mientras viviera el proceso (#320).
// La del login ya hacía las dos cosas bien, así que lo que faltaba era un solo
// sitio donde hacerlas.
package ratelimit

import (
	"net"
	"sync"
	"time"
)

// purgeThreshold — a partir de cuántas claves se hace limpieza. Mientras el mapa
// sea pequeño no merece la pena recorrerlo: el caso normal es una instalación
// con unos pocos clientes, no el que se defiende aquí.
const purgeThreshold = 1024

// Limiter admite hasta Max peticiones por clave en cualquier ventana de Window.
// Deslizante, no por bloques: el cupo no se renueva de golpe al cambiar de
// minuto, que es lo que permitía el doble ritmo.
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

// New crea un limitador. Con max <= 0 no pasa nada, que es lo que debe hacer un
// límite mal configurado: cerrar, no abrir. Sale solo de la comparación de
// AllowAt (`len >= max` con max 0 o negativo es siempre cierto), sin una guarda
// aparte que ningún test podría distinguir de esto.
func New(max int, window time.Duration) *Limiter {
	return &Limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

// Allow registra una petición de esa clave y dice si puede proceder.
func (l *Limiter) Allow(key string) bool { return l.AllowAt(key, time.Now()) }

// AllowAt es Allow con el instante explícito, para poder probar la frontera de
// la ventana sin esperar un minuto de reloj.
func (l *Limiter) AllowAt(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	list := recorta(l.hits[key], cutoff)
	if len(list) >= l.max {
		l.hits[key] = list
		return false
	}
	l.hits[key] = append(list, now)
	if len(l.hits) > purgeThreshold {
		l.purgaBloqueada(cutoff)
	}
	return true
}

// Reset vacía el estado. Para los tests del resto de paquetes, que comparten
// proceso y por tanto comparten el limitador global.
func (l *Limiter) Reset() {
	l.mu.Lock()
	l.hits = map[string][]time.Time{}
	l.mu.Unlock()
}

// Len — cuántas claves recuerda. La medida que importa cuando lo que se
// pregunta es si el mapa crece sin fin.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.hits)
}

// recorta descarta los intentos anteriores al corte. Reusa el array: la lista
// está ordenada, así que basta saltar el prefijo vencido.
func recorta(list []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for ; i < len(list) && list[i].Before(cutoff); i++ {
	}
	return list[i:]
}

// purgaBloqueada borra las claves que ya no tienen ningún intento vigente: un
// cliente que pasó una vez y no volvió deja de ocupar sitio. Llamar con mu.
func (l *Limiter) purgaBloqueada(cutoff time.Time) {
	for k, v := range l.hits {
		if len(recorta(v, cutoff)) == 0 {
			delete(l.hits, k)
		}
	}
}

// HostOf quita el puerto de un "host:puerto", incluido el formato [::1]:1234 de
// IPv6. Si no lo trae (no debería; net/http siempre lo pone), devuelve lo que
// haya.
//
// La clave sale de RemoteAddr a propósito: EasyZFS no tiene configuración de
// proxy de confianza, y sin ella X-Forwarded-For lo pone quien llama, así que
// limitar por esa cabecera sería limitar por un valor que elige el atacante.
func HostOf(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}
