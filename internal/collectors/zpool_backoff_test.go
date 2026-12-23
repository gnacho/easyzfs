// zpool_backoff_test.go — el backoff del colector de zpool tiene que VOLVER a
// su sitio cuando ZFS se recupera (#332).
//
// Lo que no puede repetirse: la variable del bucle solo se asignaba al entrar
// en el backoff, nunca al salir. El primer episodio de fallos subía 120s → 240s
// → 300s, se recuperaba, y la variable se quedaba en 300s para siempre. El
// episodio siguiente, semanas después, arrancaba ya en el tope: enterarse de
// que ZFS había vuelto costaba 5 minutos en lugar de 2, porque es el siguiente
// tick el que lo descubre.
package collectors

import (
	"context"
	"testing"
	"time"

	"easyzfs/internal/db"
	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
)

// TestElBackoffSeOlvidaAlRecuperarse — la secuencia entera, que es donde está
// el defecto: ningún paso suelto estaba mal.
func TestElBackoffSeOlvidaAlRecuperarse(t *testing.T) {
	r := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)

	// Primer episodio: dobla desde el intervalo normal hasta el tope.
	quiere := []time.Duration{2 * time.Minute, 4 * time.Minute, 5 * time.Minute, 5 * time.Minute}
	for i, exp := range quiere {
		if got := r.tras(zpoolFailsStale, false); got != exp {
			t.Fatalf("fallo %d del primer episodio: esperaba %v, got %v", i+1, exp, got)
		}
	}

	// Se recupera: vuelve al intervalo normal y el backoff se olvida.
	if got := r.tras(0, false); got != 60*time.Second {
		t.Fatalf("tras recuperarse esperaba el intervalo normal de 60s, got %v", got)
	}

	// Segundo episodio: tiene que empezar DE CERO, no en el tope.
	got := r.tras(zpoolFailsStale, false)
	if got == 5*time.Minute {
		t.Errorf("el segundo episodio arrancó directo en el tope (%v): el backoff no se "+
			"reinició y notar que ZFS vuelve cuesta 5 minutos en vez de 2", got)
	}
	if got != 2*time.Minute {
		t.Errorf("segundo episodio: esperaba %v, got %v", 2*time.Minute, got)
	}
}

// Un éxito suelto en medio de una mala racha también limpia el backoff: es lo
// que significa que la fuente respondió.
func TestUnExitoEnMedioLimpiaElBackoff(t *testing.T) {
	r := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)
	r.tras(zpoolFailsStale, false)
	r.tras(zpoolFailsStale, false) // backoff ya en 4m
	if r.backoff != 4*time.Minute {
		t.Fatalf("preparación: esperaba 4m de backoff, got %v", r.backoff)
	}
	if got := r.tras(0, true); got != 10*time.Second {
		t.Fatalf("con UI abierta y sin fallos esperaba 10s, got %v", got)
	}
	if r.backoff != 0 {
		t.Errorf("el backoff quedó en %v tras una pasada buena, esperaba 0", r.backoff)
	}
}

// Por debajo del umbral NO hay backoff: dos fallos sueltos no son una fuente
// caída, y el dashboard no tiene por qué congelarse por ellos.
func TestPorDebajoDelUmbralNoHayBackoff(t *testing.T) {
	r := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)
	for f := range zpoolFailsStale {
		if got := r.tras(f, true); got != 10*time.Second {
			t.Errorf("con %d fallos esperaba el intervalo normal de 10s, got %v", f, got)
		}
	}
}

// El backoff arranca desde el intervalo que toca AHORA, no desde uno fijo: con
// la UI abierta se espera menos, que es cuando alguien está mirando.
func TestElBackoffArrancaDesdeElIntervaloVigente(t *testing.T) {
	conUI := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)
	if got := conUI.tras(zpoolFailsStale, true); got != 20*time.Second {
		t.Errorf("con UI abierta esperaba 20s (2×10s), got %v", got)
	}
	sinUI := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)
	if got := sinUI.tras(zpoolFailsStale, false); got != 2*time.Minute {
		t.Errorf("con UI cerrada esperaba 2m (2×60s), got %v", got)
	}
}

// Nunca por encima del tope ni por debajo de cero, pase lo que pase: el valor
// acaba en time.Ticker.Reset, que con cero o negativo mata el proceso entero
// (#329).
func TestElRitmoNuncaSalePorLosExtremos(t *testing.T) {
	r := nuevoRitmoZpool(10*time.Second, 60*time.Second, 5*time.Minute)
	for i := range 50 {
		d := r.tras(zpoolFailsStale, i%2 == 0)
		if d <= 0 {
			t.Fatalf("vuelta %d: espera %v; Reset con eso revienta el proceso", i, d)
		}
		if d > 5*time.Minute {
			t.Fatalf("vuelta %d: espera %v, por encima del tope de 5m", i, d)
		}
	}
}

// Y el bucle de verdad tiene que USAR ese ritmo, no una variable suya: el tipo
// puro y Run son dos sitios, y que el primero esté bien no dice nada del cable
// (#312, #316, #318, #320, #324, #326, #328, #329).
//
// Sin medir tiempos de pared, que es como el CI cazó el test flaky de #326: con
// un PATH sin 'zpool' cada pasada falla, y lo que se comprueba es el ESTADO del
// ritmo al terminar, no cuánto tardó.
func TestElBucleUsaElRitmoDelColector(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // ni zpool ni zfs: toda pasada falla
	executil.SetSudoForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(false) })

	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	c := NewZpoolCollector(d, hub.NewHub(), nil,
		10*time.Millisecond, 10*time.Millisecond, time.Hour, func() int { return 0 })
	c.ritmo = nuevoRitmoZpool(10*time.Millisecond, 10*time.Millisecond, 80*time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	c.Run(ctx)

	if c.fails < zpoolFailsStale {
		t.Fatalf("solo acumuló %d fallos: el bucle no llegó a dar vueltas suficientes", c.fails)
	}
	if c.ritmo.backoff == 0 {
		t.Error("el bucle dio vueltas fallando y el backoff del ritmo quedó en 0: " +
			"Run no está usando el ritmo del colector")
	}
}
