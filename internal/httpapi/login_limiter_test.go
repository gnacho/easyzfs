// login_limiter_test.go — el limiter de /api/login tiene que seguir limitando
// cuando su mapa se llena, porque llenarlo es gratis para quien ataca (#339).
//
// Lo que no puede volver a pasar, MEDIDO sobre el código anterior:
//
//	CONTROL (mapa vacio): 10 intentos -> 5 rechazados por el limiter
//	tras 1100 claves basura: entradas = 1024
//	ATAQUE (mapa lleno): 50 intentos -> 0 rechazados; la clave esta en el mapa: false
//
// La clave es "IP|usuario", así que 1100 claves distintas son 1100 peticiones
// cambiando el nombre de usuario que se envía. La entrada recién creada llegaba
// a la purga con la ventana vacía y sin fallos -indistinguible de una
// abandonada- y se borraba a sí misma; desde ahí, cada clave nueva vivía fuera
// del mapa y failure() no la encontraba para anotar nada.
package httpapi

import (
	"fmt"
	"testing"
	"time"
)

// llena mete claves distintas hasta pasar el tope, como quien prueba usuarios
// inventados uno detrás de otro.
func llena(l *loginLimiter, n int, now time.Time) {
	llenaCon(l, "basura", n, now)
}

func llenaCon(l *loginLimiter, prefijo string, n int, now time.Time) {
	for i := 0; i < n; i++ {
		l.allow(fmt.Sprintf("10.0.0.1|%s%d", prefijo, i), now)
	}
}

// intentos ejercita una clave n veces contando cuántas rechaza el limiter, y
// anotando un fallo en cada intento que sí pasa (que es lo que hace el handler
// cuando la contraseña no cuela).
func intentos(l *loginLimiter, key string, n int, now time.Time) (rechazados int) {
	for i := 0; i < n; i++ {
		if ok, _ := l.allow(key, now); !ok {
			rechazados++
		} else {
			l.failure(key, now)
		}
	}
	return rechazados
}

// El caso de la issue: con el mapa en su tope, una cuenta real sigue protegida.
func TestConElMapaLlenoElLimiterSigueLimitando(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()

	// Control con el mapa vacío: la ventana deja pasar 5 por minuto.
	if r := intentos(l, "10.0.0.9|admin", 10, ahora); r != 5 {
		t.Fatalf("con el mapa vacío, 10 intentos → %d rechazados, se esperaban 5", r)
	}

	llena(l, loginMaxKeys+100, ahora)
	if n := len(l.att); n > loginMaxKeys+1 {
		t.Errorf("el mapa creció hasta %d claves con el tope en %d", n, loginMaxKeys)
	}

	// Y ahora fuerza bruta contra otra cuenta, con una clave que no existía.
	rechazados := intentos(l, "10.0.0.1|admin", 50, ahora)
	if rechazados == 0 {
		t.Fatal("50 intentos seguidos y el limiter no rechazó ni uno: con el mapa lleno " +
			"dejaba de limitar del todo, ni la ventana de 5/min ni el bloqueo de 15 min")
	}
	if rechazados < 45 {
		t.Errorf("solo rechazó %d de 50: la ventana deja pasar 5 por minuto", rechazados)
	}
}

// La clave que se está usando no puede ser víctima de la limpieza que ella
// misma dispara.
func TestLaClaveEnCursoNoSeBorraASiMisma(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()
	llena(l, loginMaxKeys+100, ahora)

	l.allow("10.0.0.1|admin", ahora)
	if _, ok := l.att["10.0.0.1|admin"]; !ok {
		t.Fatal("la clave desapareció del mapa en el mismo allow que la creó: fuera del mapa, " +
			"failure() no la encuentra y el contador de fallos no avanza nunca")
	}

	// Y el contador avanza de verdad: 10 fallos consecutivos tienen que armar
	// el bloqueo de 15 minutos.
	for i := 0; i < loginBlockAfter; i++ {
		l.failure("10.0.0.1|admin", ahora)
	}
	ok, espera := l.allow("10.0.0.1|admin", ahora.Add(time.Minute))
	if ok {
		t.Error("tras 10 fallos consecutivos no bloqueó")
	}
	if espera <= 0 || espera > loginBlockDuration {
		t.Errorf("espera devuelta fuera de rango: %v", espera)
	}
}

// Un bloqueo activo vale más que el hueco que ocupa: borrarlo lo levanta.
func TestLaHigieneNoLevantaUnBloqueoActivo(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()

	l.allow("10.0.0.7|victima", ahora)
	for i := 0; i < loginBlockAfter; i++ {
		l.failure("10.0.0.7|victima", ahora)
	}
	if ok, _ := l.allow("10.0.0.7|victima", ahora); ok {
		t.Fatal("no llegó a bloquearse")
	}

	// Avalancha de claves nuevas, y encima mucho después: la bloqueada lleva
	// rato quieta, que es justo lo que la higiene toma por abandono.
	llena(l, loginMaxKeys+200, ahora.Add(10*time.Minute))

	if _, sigue := l.att["10.0.0.7|victima"]; !sigue {
		t.Fatal("la higiene se llevó por delante un bloqueo todavía vigente: basta con " +
			"inundar de claves nuevas para levantar el bloqueo propio")
	}
	if ok, _ := l.allow("10.0.0.7|victima", ahora.Add(10*time.Minute)); ok {
		t.Error("el bloqueo dejó de aplicarse tras la avalancha")
	}
}

// Y la higiene tiene que purgar DE VERDAD: la condición anterior exigía ventana
// vacía, que no cumple ninguna entrada que haya llegado a registrar un intento,
// así que el mapa se quedaba clavado en las primeras 1024 claves para siempre.
func TestLaHigienePurgaLoQueYaNoDecideNada(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()
	llena(l, loginMaxKeys+100, ahora)
	antes := len(l.att)

	// Una hora después (cuatro veces el bloqueo), una sola petición nueva.
	l.allow("10.0.0.2|alguien", ahora.Add(time.Hour))
	if n := len(l.att); n >= antes {
		t.Errorf("una hora después el mapa sigue con %d claves (antes %d): nada se purga y "+
			"las primeras %d se quedan ocupando sitio para siempre", n, antes, loginMaxKeys)
	}
}

// El tope es un tope aunque nada haya caducado todavía.
func TestElMapaNoPasaDelTopeAunqueTodoSeaReciente(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()
	for i := 0; i < loginMaxKeys*3; i++ {
		// Todas dentro del mismo segundo: ninguna está ni cerca de caducar.
		l.allow(fmt.Sprintf("10.0.0.1|u%d", i), ahora)
	}
	if n := len(l.att); n > loginMaxKeys+1 {
		t.Errorf("%d claves con el tope en %d: un solo cliente puede fabricarlas a voluntad "+
			"cambiando el usuario, y la unidad tiene MemoryMax=256M", n, loginMaxKeys)
	}
}

// success limpia el bloqueo, que es lo que permite volver a entrar tras
// acertar. No puede romperse al tocar el resto.
func TestUnAciertoLimpiaElBloqueo(t *testing.T) {
	l := newLoginLimiter()
	ahora := time.Now()
	l.allow("10.0.0.3|admin", ahora)
	for i := 0; i < loginBlockAfter; i++ {
		l.failure("10.0.0.3|admin", ahora)
	}
	if ok, _ := l.allow("10.0.0.3|admin", ahora); ok {
		t.Fatal("no llegó a bloquearse")
	}
	l.success("10.0.0.3|admin")
	if ok, _ := l.allow("10.0.0.3|admin", ahora.Add(2*time.Minute)); !ok {
		t.Error("tras acertar la contraseña sigue bloqueado")
	}
}

// Una clave en uso sostenido no puede caducar por el reloj de su alta: si la
// higiene se la lleva, el contador de fallos vuelve a cero y basta con atacar
// despacio -más lento que la caducidad- para no bloquearse nunca.
//
// Este test afirmaba esto mismo pero con la avalancha en el MISMO instante que
// el último intento de la clave atacada, y así pasaba o fallaba según el orden
// de iteración del mapa: 3 de cada 20 pasadas en rojo. Con la avalancha un
// segundo después -el caso realista- la versión de #340 purgaba la clave 200 de
// 200 veces (#343). Ahora llega después a propósito.
func TestUnaClaveEnUsoSostenidoSobreviveALaHigiene(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()
	llena(l, loginMaxKeys+100, t0)

	// Nueve fallos: uno menos de los que arman el bloqueo.
	l.allow("10.0.0.1|admin", t0)
	for i := 0; i < loginBlockAfter-1; i++ {
		l.failure("10.0.0.1|admin", t0)
	}

	// Veinte minutos después -más de lo que dura un bloqueo- el mismo cliente
	// vuelve, y un segundo más tarde otros inundan el mapa.
	t1 := t0.Add(20 * time.Minute)
	l.allow("10.0.0.1|admin", t1)
	llenaCon(l, "otros", loginMaxKeys+200, t1.Add(time.Second))

	// El décimo fallo tiene que bloquear. Si la clave se purgó por el camino,
	// failure() no la encuentra y no anota nada.
	l.failure("10.0.0.1|admin", t1.Add(2*time.Second))
	if ok, _ := l.allow("10.0.0.1|admin", t1.Add(3*time.Second)); ok {
		t.Error("el décimo fallo no bloqueó: la clave se purgó pese a estar en uso, así que " +
			"el contador volvió a cero y atacar más despacio que la caducidad sale gratis")
	}
}

// Borrar los fallos ya acumulados no puede salir más barato que ganarlos. Si
// una avalancha de claves vírgenes desaloja a las que llevan fallos encima, el
// contador se resetea a voluntad y el bloqueo no arma nunca: es el bypass de
// #339 otra vez, solo que cobrando peaje.
func TestLosFallosAcumuladosNoSeBorranInundandoElMapa(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()

	// Cincuenta clientes a medio camino del bloqueo.
	const cuantos = 50
	for i := 0; i < cuantos; i++ {
		k := fmt.Sprintf("10.0.0.5|medio%d", i)
		l.allow(k, t0)
		for j := 0; j < loginBlockAfter/2; j++ {
			l.failure(k, t0)
		}
	}

	// Y ahora la avalancha: claves nuevas que no han fallado nada.
	llenaCon(l, "aval", loginMaxKeys+500, t0.Add(time.Second))

	vivas := 0
	for i := 0; i < cuantos; i++ {
		if _, ok := l.att[fmt.Sprintf("10.0.0.5|medio%d", i)]; ok {
			vivas++
		}
	}
	if vivas < cuantos {
		t.Errorf("solo %d de %d claves con fallos acumulados sobreviven a una avalancha de "+
			"claves vírgenes: lo que se desaloja primero tiene que ser lo que no recuerda nada",
			vivas, cuantos)
	}
}

// Y el tope sigue siendo un tope aunque TODAS las claves tengan fallos: si
// proteger lo que recuerda algo se convierte en no desalojar nunca, el mapa
// crece sin límite contra el MemoryMax=256M de la unidad.
func TestElTopeSeRespetaAunqueTodasTenganFallos(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()
	for i := 0; i < loginMaxKeys*2; i++ {
		k := fmt.Sprintf("10.0.0.6|f%d", i)
		l.allow(k, t0)
		l.failure(k, t0)
	}
	if n := len(l.att); n > loginMaxKeys+1 {
		t.Errorf("%d claves con el tope en %d: todas tienen fallos y ninguna se desaloja",
			n, loginMaxKeys)
	}
}

// Variante lenta del mismo ataque: en vez de inundar, esperar. Si los fallos
// caducan por el reloj, nueve fallos y un cuarto de hora de silencio dejan el
// contador a cero, y se puede probar a 36 contraseñas por hora indefinidamente
// sin que el bloqueo arme nunca.
func TestLosFallosNoCaducanPorEsperar(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()

	l.allow("10.0.0.8|admin", t0)
	for i := 0; i < loginBlockAfter-1; i++ {
		l.failure("10.0.0.8|admin", t0)
	}

	// Veinte minutos de silencio de ESA clave, con el login usándose por otros,
	// que es lo que dispara la higiene.
	tarde := t0.Add(20 * time.Minute)
	llena(l, loginMaxKeys+100, tarde)

	if _, sigue := l.att["10.0.0.8|admin"]; !sigue {
		t.Fatal("la clave con nueve fallos se purgó por llevar un rato callada: basta con " +
			"esperar más que la caducidad entre tandas para no bloquearse jamás")
	}

	// El décimo fallo, veinte minutos después, tiene que bloquear igual.
	l.allow("10.0.0.8|admin", tarde)
	l.failure("10.0.0.8|admin", tarde)
	if ok, _ := l.allow("10.0.0.8|admin", tarde.Add(time.Second)); ok {
		t.Error("el décimo fallo no bloqueó tras la espera: el contador se había reiniciado")
	}
}

// Y el caso extremo del tramo (c): cuando TODO lo que queda está bloqueado y hay
// que sacrificar bloqueos, el que no puede caer es el de la clave que se está
// atendiendo, porque entonces el propio intento levanta su propio bloqueo.
func TestTocarUnaClaveBloqueadaNoLevantaSuBloqueo(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()

	bloquea := func(k string, cuando time.Time) {
		l.allow(k, cuando)
		for i := 0; i < loginBlockAfter; i++ {
			l.failure(k, cuando)
		}
	}

	// La víctima se bloquea la primera, así que es la más antigua: justo la
	// que un desalojo por antigüedad elegiría.
	bloquea("10.0.0.4|victima", t0)
	for i := 0; i < loginMaxKeys+50; i++ {
		bloquea(fmt.Sprintf("10.0.0.4|otra%d", i), t0.Add(time.Duration(i+1)*time.Millisecond))
	}

	// Y ahora la víctima vuelve a intentarlo, lo que dispara la higiene con el
	// mapa lleno de bloqueos.
	ok, espera := l.allow("10.0.0.4|victima", t0.Add(time.Second))
	if ok {
		t.Error("el intento de una clave bloqueada levantó su propio bloqueo al disparar la " +
			"higiene: reintentar sería la forma de desbloquearse")
	}
	if espera <= 0 {
		t.Errorf("espera devuelta %v: el bloqueo ya no cuenta", espera)
	}
}

// La clave recién creada tampoco puede caer cuando TODAS las demás llevan
// fallos encima: es la única del tramo que se desaloja primero, y llenar el mapa
// de claves con un fallo cuesta mil peticiones. Si cayera, volveríamos a #339:
// fuera del mapa, failure() no la encuentra y el contador no avanza.
func TestUnaClaveNuevaNoSeBorraEntreClavesConFallos(t *testing.T) {
	l := newLoginLimiter()
	t0 := time.Now()
	for i := 0; i < loginMaxKeys+100; i++ {
		k := fmt.Sprintf("10.0.0.2|conFallo%d", i)
		l.allow(k, t0)
		l.failure(k, t0)
	}

	const nueva = "10.0.0.2|admin"
	l.allow(nueva, t0.Add(time.Second))
	if _, ok := l.att[nueva]; !ok {
		t.Fatal("la clave nueva se borró en el mismo allow que la creó por ser la única sin " +
			"fallos: fuera del mapa, failure() no la encuentra y no se bloquea nunca")
	}
	for i := 0; i < loginBlockAfter; i++ {
		l.failure(nueva, t0.Add(time.Second))
	}
	if ok, _ := l.allow(nueva, t0.Add(2*time.Second)); ok {
		t.Error("tras diez fallos no bloqueó: el contador no llegó a avanzar")
	}
}
