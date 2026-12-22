// Política de reintento (#232): qué se reintenta, cuánto se espera y qué pasa
// si el servicio se apaga a mitad de la secuencia.
package webhook

import (
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

// deadAddr devuelve una dirección que rechaza la conexión: se abre un puerto y
// se cierra, así que nadie escucha pero la dirección es válida. Es el caso
// corriente de un receptor caído o reiniciándose.
func deadAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return "http://" + addr
}

// Un error de transporte TIENE que esperar entre intentos. Antes no lo hacía
// (`retryable` solo se activaba para *httpStatusError), así que los cuatro
// intentos contra un puerto cerrado se gastaban en 1 ms y la alerta iba a la
// DLQ sin dar al receptor ni un respiro.
func TestNetworkErrorWaitsBetweenAttempts(t *testing.T) {
	const delay = 80 * time.Millisecond
	n, cleanup := newTestNotifier(t, deadAddr(t), Config{
		Timeout: time.Second, Retries: 2, RetryDelay: delay,
	})
	defer cleanup()

	start := time.Now()
	n.sendWithRetry(ev(21))
	elapsed := time.Since(start)

	// Dos esperas como mínimo: delay y 2*delay, sin contar el jitter.
	if min := 3 * delay; elapsed < min {
		t.Errorf("tres intentos contra un puerto cerrado tardaron %v; sin backoff. Mínimo esperado %v", elapsed, min)
	}
	var nDLQ int
	if err := n.db.QueryRow("SELECT COUNT(*) FROM webhook_events WHERE event_id='21'").Scan(&nDLQ); err != nil {
		t.Fatal(err)
	}
	if nDLQ != 1 {
		t.Errorf("webhook_events = %d, esperada 1 tras agotar los reintentos", nDLQ)
	}
}

// El backoff está acotado: sin tope, WEBHOOK_RETRIES=20 (valor admitido) sale a
// 291 horas de sleeps, con seis días en una sola espera.
func TestBackoffIsCapped(t *testing.T) {
	n := NewNotifier(Config{Retries: 20, RetryDelay: time.Second}, nil, func() string { return "" })
	defer n.Close()

	var total time.Duration
	for attempt := 0; attempt < 20; attempt++ {
		d := n.backoff(attempt)
		if d > maxBackoff+time.Second { // + el jitter, que como mucho es RetryDelay
			t.Fatalf("intento %d espera %v, por encima del tope %v", attempt, d, maxBackoff)
		}
		total += d
	}
	if total > 30*time.Minute {
		t.Errorf("la secuencia completa suma %v; con 20 reintentos debería quedarse en minutos", total)
	}
	// Y hasta llegar al tope sigue creciendo: acotar no es aplanar.
	if n.backoff(3) <= n.backoff(0) {
		t.Errorf("el backoff no crece: intento 0 = %v, intento 3 = %v", n.backoff(0), n.backoff(3))
	}
}

// El desplazamiento 1<<attempt desbordaba con suficientes reintentos; el cálculo
// acotado no puede dar una espera negativa ni absurda por mucho que se pida.
func TestBackoffNeverOverflows(t *testing.T) {
	n := NewNotifier(Config{Retries: 64, RetryDelay: time.Second}, nil, func() string { return "" })
	defer n.Close()
	for _, attempt := range []int{31, 62, 63, 64, 1000} {
		if d := n.backoff(attempt); d <= 0 || d > maxBackoff+time.Second {
			t.Errorf("backoff(%d) = %v, fuera de rango", attempt, d)
		}
	}
}

// Apagar no debe esperar a que termine la secuencia de reintentos. Antes Close()
// tardaba lo que sumasen TODOS los intentos pendientes (24 s medidos con un
// RetryDelay de 3 s), porque time.Sleep no lo interrumpe nadie.
func TestCloseInterruptsBackoff(t *testing.T) {
	var hits int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable) // 5xx: reintentable
	}))
	defer srv.Close()

	n, cleanup := newTestNotifier(t, srv.URL, Config{
		Timeout: time.Second, Retries: 5, RetryDelay: 2 * time.Second,
	})
	defer cleanup()

	n.Notify(ev(22))
	// Esperar a que el primer intento haya salido y el worker esté en la espera.
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		got := hits
		mu.Unlock()
		if got >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("el worker no llegó a intentar el envío")
		}
		time.Sleep(10 * time.Millisecond)
	}

	start := time.Now()
	n.Close()
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Errorf("Close() tardó %v: está esperando la secuencia de reintentos, no el apagado", elapsed)
	}
}

// Y el evento que el apagado interrumpe queda anotado, no se pierde callando.
func TestEventAbandonedOnShutdownGoesToDLQ(t *testing.T) {
	n, cleanup := newTestNotifier(t, deadAddr(t), Config{
		Timeout: time.Second, Retries: 5, RetryDelay: 2 * time.Second,
	})
	defer cleanup()

	done := make(chan struct{})
	go func() {
		defer close(done)
		n.sendWithRetry(ev(23))
	}()
	time.Sleep(150 * time.Millisecond) // que entre en la primera espera
	n.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sendWithRetry no volvió tras el apagado")
	}

	var reason string
	if err := n.db.QueryRow("SELECT error FROM webhook_events WHERE event_id='23'").Scan(&reason); err != nil {
		t.Fatalf("el evento abandonado no se anotó en la DLQ: %v", err)
	}
	if want := "apagado"; len(reason) == 0 || !contains(reason, want) {
		t.Errorf("razón anotada %q, esperaba que mencionase %q", reason, want)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
