// ratelimit_test.go — las dos propiedades que faltaban (#320).
package ratelimit

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

// Lo que no puede volver a pasar: con ventana fija, el cupo se renovaba de
// golpe al cambiar de minuto, así que colocando los intentos en la frontera
// pasaban casi el doble. Medido entonces, con el límite en 10/min: 19 aceptados
// en unos dos segundos.
func TestLaFronteraDeLaVentanaNoRegalaUnCupoNuevo(t *testing.T) {
	const max = 10
	l := New(max, time.Minute)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	// Un intento que abre la ventana y el resto del cupo al filo del minuto.
	if !l.AllowAt("ip", t0) {
		t.Fatal("el primer intento debería pasar")
	}
	aceptados := 1
	for i := 0; i < max+5; i++ {
		if l.AllowAt("ip", t0.Add(59*time.Second)) {
			aceptados++
		}
	}
	if aceptados != max {
		t.Fatalf("dentro de la ventana pasaron %d, el límite es %d", aceptados, max)
	}

	// Dos segundos después: con ventana fija aquí empezaba un minuto nuevo y
	// entraba el cupo entero otra vez.
	enLaFrontera := 0
	for i := 0; i < max+5; i++ {
		if l.AllowAt("ip", t0.Add(61*time.Second)) {
			enLaFrontera++
		}
	}
	if total := aceptados + enLaFrontera; total > max+1 {
		t.Errorf("en ~2 s pasaron %d intentos con el límite en %d/min "+
			"(el +1 es el del segundo 0, que ya ha salido de la ventana)", total, max)
	}

	// Y pasado el minuto entero desde cada intento, el cupo sí vuelve: esto no
	// es un bloqueo permanente.
	if !l.AllowAt("ip", t0.Add(2*time.Minute)) {
		t.Error("pasada la ventana entera debería volver a permitir")
	}
}

// Y lo otro: el mapa no olvidaba una IP jamás. 112 bytes por dirección distinta
// retenidos mientras viviera el proceso, en el único limitador que está delante
// de la autenticación.
func TestLasClavesVencidasSeOlvidan(t *testing.T) {
	l := New(5, time.Minute)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for i := 0; i < purgeThreshold*3; i++ {
		l.AllowAt(fmt.Sprintf("10.0.%d.%d", i/256, i%256), t0)
	}
	if n := l.Len(); n > purgeThreshold*3 {
		t.Fatalf("recuerda %d claves de %d vistas", n, purgeThreshold*3)
	}
	visto := l.Len()

	// Una petición más, ya fuera de la ventana de todas las anteriores: la
	// limpieza se las lleva.
	l.AllowAt("10.99.99.99", t0.Add(2*time.Minute))
	if n := l.Len(); n > 2 {
		t.Errorf("tras vencer la ventana sigue recordando %d claves de %d; "+
			"un cliente que pasó una vez y no volvió no debe ocupar sitio", n, visto)
	}
}

// Y que el que sigue dentro de la ventana no se pierda con la limpieza: eso
// sería regalar el cupo justo a quien está golpeando.
func TestLaLimpiezaNoBorraAQuienSigueActivo(t *testing.T) {
	l := New(3, time.Minute)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		if !l.AllowAt("activa", t0.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("intento %d: debería pasar", i)
		}
	}
	// Mucho ruido de otras IPs para forzar la purga.
	for i := 0; i < purgeThreshold+10; i++ {
		l.AllowAt(fmt.Sprintf("10.1.%d.%d", i/256, i%256), t0.Add(10*time.Second))
	}
	if l.AllowAt("activa", t0.Add(11*time.Second)) {
		t.Error("la IP activa recuperó cupo al purgarse otras")
	}
}

// Un límite mal configurado cierra, no abre.
func TestLimiteNoPositivoCierra(t *testing.T) {
	for _, max := range []int{0, -1} {
		if New(max, time.Minute).Allow("ip") {
			t.Errorf("max=%d dejó pasar", max)
		}
	}
}

func TestHostOfQuitaElPuerto(t *testing.T) {
	casos := map[string]string{
		"192.168.1.5:40000":   "192.168.1.5",
		"[2001:db8::1]:40000": "2001:db8::1",
		"[::1]:8080":          "::1",
		"192.168.1.5":         "192.168.1.5", // sin puerto: tal cual
	}
	for entrada, quiero := range casos {
		if got := HostOf(entrada); got != quiero {
			t.Errorf("HostOf(%q) = %q, esperaba %q", entrada, got, quiero)
		}
	}
}

// La medida que motivó todo esto: muchas IPs distintas, cada una con una sola
// petición, no se quedan en memoria. Antes eran 112 bytes por dirección,
// retenidos mientras viviera el proceso.
//
// El techo se calcula con el ritmo del propio test en vez de ponerse a ojo:
// desde #347 el mapa se recorre como mucho una vez por media ventana, así que
// entre dos recorridos se acumulan las claves vencidas de ese rato. Lo que el
// diseño garantiza es ventana + media ventana de tráfico, no "ventana justa", y
// un techo que no lo recoja falla por una razón que no es un fallo.
func TestMuchasIPsDeUnaSolaPeticionNoSeAcumulan(t *testing.T) {
	if testing.Short() {
		t.Skip("mide memoria")
	}
	l := New(30, time.Minute)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	const n = 200000
	// Variable y no constante: con ambos operandos constantes la división del
	// techo no sería entera y el compilador no la deja truncar.
	cadencia := 35 * time.Millisecond
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for i := 0; i < n; i++ {
		// Repartidas en dos horas: cuando entra la siguiente, la anterior ya
		// venció, que es el caso de un escaneo sostenido.
		l.AllowAt(fmt.Sprintf("[2001:db8::%x]", i), t0.Add(time.Duration(i)*cadencia))
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	runtime.KeepAlive(l)
	porEntrada := float64(m1.HeapAlloc-m0.HeapAlloc) / n
	t.Logf("%d IPs → %.1f MB retenidos (%.0f bytes/IP), %d claves en el mapa",
		n, float64(m1.HeapAlloc-m0.HeapAlloc)/1e6, porEntrada, l.Len())
	techo := int(float64(time.Minute)*1.5/float64(cadencia)) * 12 / 10 // +20% de holgura
	if l.Len() > techo {
		t.Errorf("el mapa guarda %d claves tras %d IPs de una sola petición (techo %d: "+
			"ventana y media al ritmo de este test)", l.Len(), n, techo)
	}
	if l.Len() > maxKeys {
		t.Errorf("el mapa guarda %d claves, por encima del tope duro %d", l.Len(), maxKeys)
	}
}

// Y que el handler de verdad responde 429 (el limitador solo dice sí o no; el
// código lo pone quien lo usa).
func TestEjemploDeUsoEnUnHandler(t *testing.T) {
	l := New(2, time.Minute)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !l.Allow(HostOf(r.RemoteAddr)) {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	codigos := []int{}
	for i := 0; i < 3; i++ {
		r := httptest.NewRequest("POST", "/", nil)
		r.RemoteAddr = "10.0.0.1:1234"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		codigos = append(codigos, w.Code)
	}
	if fmt.Sprint(codigos) != "[200 200 429]" {
		t.Errorf("códigos = %v, esperaba [200 200 429]", codigos)
	}
}

// --- #347: el recorrido del mapa, amortizado y con tope ---

// El invariante que importa: lo que cuesta atender una petición no puede
// depender de cuántas IPs distintas se hayan visto, porque ese número lo elige
// quien ataca. Se mide contando recorridos completos del mapa y no microsegundos
// de reloj de pared, que dependen de lo cargada que esté la máquina y harían el
// test inútil en CI.
//
// Antes se recorría en CADA petición en cuanto el mapa pasaba de
// purgeThreshold: 200.000 peticiones eran ~199.000 recorridos de un mapa cada
// vez más grande, x4,1 por cada vez que se doblaba n.
func TestElCosteDeUnaPeticionNoCreceConElNumeroDeClaves(t *testing.T) {
	// n está por encima del tope duro para que el test recorra los dos caminos
	// (amortización y recorte), pero no más: con el arreglo revertido esto
	// vuelve a ser cuadrático, y un n de seis cifras bajo -race deja de
	// terminar. Con 20.000 el fallo se ve igual de claro (unos 19.000
	// recorridos frente a un techo de 39) y tarda segundos.
	const n = 20_000
	l := New(30, time.Minute)
	ahora := time.Now()
	for i := 0; i < n; i++ {
		l.AllowAt(fmt.Sprintf("2001:db8:1234:5678:%x:%x:%x:%x",
			i>>24, i>>16&0xffff, i>>8&0xff, i&0xff), ahora)
	}

	// Con el tope en maxKeys y el recorte hasta targetKeys, cada recorrido deja
	// sitio para maxKeys-targetKeys peticiones más, así que la cuenta no puede
	// pasar de eso ni de lejos. Se deja holgura: lo que se vigila es el orden de
	// magnitud, no el número exacto.
	techo := 4 * n / (maxKeys - targetKeys)
	if l.recorridos > techo {
		t.Errorf("%d recorridos completos del mapa para %d peticiones (techo %d): "+
			"el coste por petición vuelve a crecer con el tamaño del mapa",
			l.recorridos, n, techo)
	}
	if l.recorridos == 0 {
		t.Errorf("ni un solo recorrido en %d peticiones: el mapa no se está acotando", n)
	}
}

// Y el tope es un tope: la purga por caducidad no acota nada mientras la
// avalancha esté dentro de la ventana, porque no hay nada vencido que borrar.
func TestElMapaNoPasaDelTopeDuro(t *testing.T) {
	l := New(30, time.Minute)
	ahora := time.Now()
	for i := 0; i < maxKeys*3; i++ {
		l.AllowAt(fmt.Sprintf("2001:db8:aaaa::%x", i), ahora)
	}
	if got := l.Len(); got > maxKeys {
		t.Errorf("el mapa llegó a %d claves con el tope en %d, y todas dentro de la ventana",
			got, maxKeys)
	}
}

// Desalojar a quien ya agotó su cupo sería regalarle uno nuevo: el desalojo
// tiene que empezar por las claves que menos intentos vigentes tienen.
func TestElDesalojoNoRegalaCupoAQuienYaLoAgoto(t *testing.T) {
	l := New(30, time.Minute)
	ahora := time.Now()
	const victima = "203.0.113.9"
	for i := 0; i < 30; i++ {
		l.AllowAt(victima, ahora)
	}
	if l.AllowAt(victima, ahora) {
		t.Fatal("la clave debería haber agotado su cupo tras 30 intentos")
	}

	// Avalancha de claves nuevas, cada una con un solo intento.
	for i := 0; i < maxKeys*2; i++ {
		l.AllowAt(fmt.Sprintf("2001:db8:bbbb::%x", i), ahora)
	}

	if l.AllowAt(victima, ahora) {
		t.Error("tras inundar el mapa de claves nuevas, la clave sin cupo volvió a tenerlo: " +
			"el desalojo la sacrificó antes que a las que no habían gastado nada")
	}
}

// La clave que se está atendiendo tampoco puede desalojarse a sí misma. Es la
// que menos intentos tiene por definición cuando acaba de nacer, o sea la
// primera candidata, y si desaparece su intento no queda anotado en ninguna
// parte: rotar de IP cada petición saldría gratis.
func TestLaClaveEnCursoNoSeDesalojaASiMisma(t *testing.T) {
	l := New(30, time.Minute)
	ahora := time.Now()
	// Mapa lleno de claves con DOS intentos, para que la nueva sea la más débil.
	for i := 0; i < maxKeys*2; i++ {
		k := fmt.Sprintf("2001:db8:cccc::%x", i)
		l.AllowAt(k, ahora)
		l.AllowAt(k, ahora)
	}
	const nueva = "203.0.113.77"
	l.AllowAt(nueva, ahora)
	if _, ok := l.hits[nueva]; !ok {
		t.Fatal("la clave nueva se borró en la misma llamada que la creó: su intento no " +
			"quedó anotado, así que rotar de IP cada petición sale gratis")
	}
}

// Y lo que ya garantizaba #320 sigue en pie: una IP que pasó y no volvió deja
// de ocupar sitio en cuanto caduca.
func TestLasClavesVencidasSiguenOlvidandoseTrasElTope(t *testing.T) {
	l := New(30, time.Minute)
	ahora := time.Now()
	for i := 0; i < purgeThreshold*3; i++ {
		l.AllowAt(fmt.Sprintf("2001:db8:dddd::%x", i), ahora)
	}
	if l.Len() <= purgeThreshold {
		t.Fatalf("el mapa tendría que tener más de %d claves vivas, tiene %d", purgeThreshold, l.Len())
	}
	// Dos minutos después, con la ventana en uno, no queda nada vigente.
	l.AllowAt("203.0.113.1", ahora.Add(2*time.Minute))
	if got := l.Len(); got != 1 {
		t.Errorf("tras caducar todo, el mapa recuerda %d claves y debería recordar solo la última", got)
	}
}
