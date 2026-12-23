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
	"sort"
	"sync"
	"time"
)

// Topes del mapa. El caso normal es una instalación con unos pocos clientes;
// todo esto solo existe para el que no lo es.
//
//   - purgeThreshold: por debajo de esto no se recorre el mapa. Recorrerlo
//     cuesta más que la memoria que ahorraría.
//   - maxKeys: tope duro. La purga por caducidad no acota nada mientras la
//     avalancha esté dentro de la ventana, porque entonces no hay nada vencido
//     que borrar (misma lección que #339 y #343).
//   - targetKeys: a cuánto se baja al recortar. Dejarlo justo en el tope haría
//     que la siguiente petición volviera a recortar, que es el problema que se
//     está arreglando; con holgura, hacen falta maxKeys-targetKeys peticiones
//     antes del siguiente recorrido.
const (
	purgeThreshold = 1024
	maxKeys        = 8192
	targetKeys     = maxKeys * 3 / 4
)

// Limiter admite hasta Max peticiones por clave en cualquier ventana de Window.
// Deslizante, no por bloques: el cupo no se renueva de golpe al cambiar de
// minuto, que es lo que permitía el doble ritmo.
type Limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time

	// ultimaPurga — cuándo se recorrió el mapa por última vez. Es lo que
	// convierte el recorrido en amortizado en lugar de una vez por petición.
	ultimaPurga time.Time

	// recorridos — cuántas veces se ha recorrido el mapa entero. Es la medida
	// que hace falsable el arreglo de #347: el coste por petición no se puede
	// medir en microsegundos de reloj de pared sin escribir un test que falle
	// según la carga de la máquina, pero contar recorridos sí es determinista.
	recorridos int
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
	l.higieneBloqueada(key, now, cutoff)
	return true
}

// Reset vacía el estado. Para los tests del resto de paquetes, que comparten
// proceso y por tanto comparten el limitador global.
func (l *Limiter) Reset() {
	l.mu.Lock()
	l.hits = map[string][]time.Time{}
	l.ultimaPurga = time.Time{}
	l.recorridos = 0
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

// higieneBloqueada acota el mapa. Recorrerlo es O(n) por naturaleza; lo que no
// puede ser es hacerlo n veces, que es lo que hacía (#347): se llamaba en CADA
// petición en cuanto el mapa pasaba de purgeThreshold, así que el coste por
// petición crecía con el número de IPs distintas vistas en la última ventana, y
// ese número lo elige quien ataca variando la dirección de origen. MEDIDO sobre
// la versión anterior, x4,1 por cada vez que se dobla n -cuadrático exacto-:
// 129 ms para 5.000 claves, 6,45 s para 40.000, y 890 µs POR PETICIÓN con
// 100.000 vivas, que es un core entero dedicado a recorrer un mapa.
//
// Dos reglas, y hay que llamar con mu:
//
//  1. El recorrido se hace como mucho una vez por media ventana. Entre medias
//     el mapa puede tener claves vencidas de sobra: ocupan memoria, no deciden
//     nada, y borrarlas antes no cambia ninguna respuesta.
//  2. Si aun así se pasa del tope duro, se recorta hasta targetKeys, y el orden
//     importa: primero las que menos intentos vigentes tienen. Desalojar una
//     clave que ha agotado su cupo le regala un cupo nuevo, así que las que
//     están al límite son las últimas en caer.
//
// Lo segundo deja un peaje, no una puerta: para desplazar una clave que ya
// consumió su cupo hay que llenar el mapa de claves con tantos intentos como
// ella, y esos intentos los limita este mismo limitador. El del login, que es
// el que de verdad protege algo, es otro y tiene argon2id detrás (#343).
func (l *Limiter) higieneBloqueada(actual string, now, cutoff time.Time) {
	if len(l.hits) <= purgeThreshold {
		return
	}
	if now.Sub(l.ultimaPurga) < l.window/2 && len(l.hits) <= maxKeys {
		return
	}
	l.ultimaPurga = now
	l.recorridos++

	// 1) Fuera lo que ya no decide nada. De paso se recorta la lista de las que
	// se quedan: media ventana de intentos vencidos por clave no es memoria que
	// merezca la pena conservar.
	for k, v := range l.hits {
		if k == actual {
			continue
		}
		vivos := recorta(v, cutoff)
		if len(vivos) == 0 {
			delete(l.hits, k)
			continue
		}
		l.hits[k] = vivos
	}
	if len(l.hits) <= maxKeys {
		return
	}

	// 2) Tope duro. Las que menos intentos vigentes tienen, primero.
	type viva struct {
		key      string
		intentos int
	}
	vivas := make([]viva, 0, len(l.hits))
	for k, v := range l.hits {
		if k == actual {
			continue
		}
		vivas = append(vivas, viva{key: k, intentos: len(v)})
	}
	sort.Slice(vivas, func(i, j int) bool { return vivas[i].intentos < vivas[j].intentos })
	for _, v := range vivas {
		if len(l.hits) <= targetKeys {
			return
		}
		delete(l.hits, v.key)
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
