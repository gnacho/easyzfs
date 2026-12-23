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
func TestMuchasIPsDeUnaSolaPeticionNoSeAcumulan(t *testing.T) {
	if testing.Short() {
		t.Skip("mide memoria")
	}
	l := New(30, time.Minute)
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	const n = 200000
	var m0, m1 runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m0)
	for i := 0; i < n; i++ {
		// Repartidas en dos horas: cuando entra la siguiente, la anterior ya
		// venció, que es el caso de un escaneo sostenido.
		l.AllowAt(fmt.Sprintf("[2001:db8::%x]", i), t0.Add(time.Duration(i)*35*time.Millisecond))
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	runtime.KeepAlive(l)
	porEntrada := float64(m1.HeapAlloc-m0.HeapAlloc) / n
	t.Logf("%d IPs → %.1f MB retenidos (%.0f bytes/IP), %d claves en el mapa",
		n, float64(m1.HeapAlloc-m0.HeapAlloc)/1e6, porEntrada, l.Len())
	if l.Len() > purgeThreshold*2 {
		t.Errorf("el mapa guarda %d claves tras %d IPs de una sola petición", l.Len(), n)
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
