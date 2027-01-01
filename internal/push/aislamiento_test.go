package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// dosUsuarios — 'a-lento' (primero en la lista) con un servicio que pide esperar
// y 'admin' con uno que responde bien. Devuelve cuántos avisos recibió admin.
func dosUsuarios(t *testing.T) (*Sender, *atomic.Int32) {
	t.Helper()
	d := nuevaBD(t)
	if _, err := d.Exec("INSERT INTO users(user, pass_hash, role) VALUES ('a-lento','x','user')"); err != nil {
		t.Fatal(err)
	}
	s := New(cfgConClaves(t), d, hubFalso{})
	mal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "31536000")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(mal.Close)
	recibidas := &atomic.Int32{}
	bien := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recibidas.Add(1)
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(bien.Close)
	for _, x := range [][2]string{{"a-lento", mal.URL + "/a"}, {"admin", bien.URL + "/b"}} {
		p, a := clavesSub(t)
		if err := s.Subscribe(context.Background(), x[0], x[1], p, a, "es", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	return s, recibidas
}

// llegaCon — f en segundo plano; ¿recibió admin n avisos antes de 5 s?
func llegaCon(t *testing.T, recibidas *atomic.Int32, n int32, f func(context.Context)) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	fin := make(chan struct{})
	go func() { defer close(fin); f(ctx) }()
	defer func() { cancel(); <-fin }()
	for limite := time.Now().Add(5 * time.Second); time.Now().Before(limite); time.Sleep(10 * time.Millisecond) {
		if recibidas.Load() >= n {
			return
		}
	}
	t.Fatalf("avisos recibidos = %d, esperaba %d: una suscripción que hace esperar retiene a las demás", recibidas.Load(), n)
}

// Una suscripción cuyo servicio pide esperar no retrasa a las demás.
func TestUnaSuscripcionLentaNoRetieneALasDemas(t *testing.T) {
	s, recibidas := dosUsuarios(t)
	a := alertaPrueba()
	a.Level = "crit"
	llegaCon(t, recibidas, 1, func(ctx context.Context) { s.Notify(ctx, a) })
}

// Ni en el vaciado de la cola de las horas de silencio, tampoco la que entre
// en un tick posterior mientras la lenta sigue esperando.
func TestLaColaDeUnUsuarioNoRetieneALosDemas(t *testing.T) {
	s, recibidas := dosUsuarios(t)
	for _, u := range []string{"a-lento", "admin"} {
		if err := s.enqueue(context.Background(), u, alertaPrueba()); err != nil {
			t.Fatal(err)
		}
	}
	llegaCon(t, recibidas, 2, func(ctx context.Context) {
		primero := make(chan struct{})
		go func() { defer close(primero); s.drainQueue(ctx) }()
		for recibidas.Load() == 0 && ctx.Err() == nil {
			time.Sleep(10 * time.Millisecond)
		}
		if ctx.Err() == nil {
			// Otro aviso para admin, y el tick siguiente.
			time.Sleep(200 * time.Millisecond)
			_ = s.enqueue(ctx, "admin", alertaPrueba())
			s.drainQueue(ctx)
		}
		<-primero
	})
}

// Retry-After manda como espera mínima, pero con tope: sin él, un servicio que
// pidiera un año dejaba una goroutine dormida un año por cada alerta.
func TestRetryAfterTieneTope(t *testing.T) {
	s, _ := dosUsuarios(t)
	esperas := make(chan time.Duration, 10)
	s.sleep = func(_ context.Context, d time.Duration) { esperas <- d }
	s.Notify(context.Background(), alertaPrueba())
	close(esperas)
	n := 0
	for d := range esperas {
		n++
		if d > 10*time.Minute {
			t.Errorf("espera de %v, el tope es 10 min", d)
		}
	}
	if n != maxIntentos-1 {
		t.Errorf("%d esperas, esperaba %d", n, maxIntentos-1)
	}
}
