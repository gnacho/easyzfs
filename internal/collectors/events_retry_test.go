// events_retry_test.go — el colector de eventos no puede abandonar (#326).
//
// Lo que no puede volver a pasar: tras dos arranques que morían en menos de 3
// segundos, Run() se salía del bucle y no volvía a intentarlo jamás. Medido con
// un zpool que fallaba dos veces y habría funcionado a la tercera: Run() volvía
// a los 5,06 s y el colector quedaba apagado hasta reiniciar el servicio, con
// las alertas por eventos de ZFS (checksum, io, vdev) perdidas en silencio.
package collectors

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/executil"
)

// sudoOriginal — cómo estaba la decisión de sudo antes de que estos tests la
// pisaran, para devolverla al acabar.
var sudoOriginal = executil.SudoEnabled()

// zpoolDeMentira instala en el PATH un 'zpool' que registra cada invocación
// (número y marca de tiempo en milisegundos) y se comporta según el guion que
// se le pase: "fallo" sale al instante, "vive:<ms>" espera y sale con error.
// El último tramo del guion se repite para siempre.
func zpoolDeMentira(t *testing.T, guion ...string) (registro func() []invocacion) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "invocaciones")
	casos := make([]string, 0, len(guion))
	for i, g := range guion {
		if g == "fallo" {
			casos = append(casos, "  "+strconv.Itoa(i+1)+") ;;")
			continue
		}
		ms := strings.TrimPrefix(g, "vive:")
		casos = append(casos, "  "+strconv.Itoa(i+1)+") sleep 0."+ms+" ;;")
	}
	ultimo := guion[len(guion)-1]
	porDefecto := "  *) ;;"
	if strings.HasPrefix(ultimo, "vive:") {
		porDefecto = "  *) sleep 0." + strings.TrimPrefix(ultimo, "vive:") + " ;;"
	}
	stub := "#!/bin/sh\n" +
		"n=$(cat " + log + ".n 2>/dev/null || echo 0); n=$((n+1)); echo $n > " + log + ".n\n" +
		"echo \"$n $(date +%s%3N)\" >> " + log + "\n" +
		"case $n in\n" + strings.Join(casos, "\n") + "\n" + porDefecto + "\nesac\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// La decisión de sudo se toma al cargar el paquete, así que una variable de
	// entorno puesta aquí llega tarde: sin esto el stub ni se ejecuta, porque
	// lo que falla es el 'sudo -n' de delante.
	executil.SetSudoForTest(false)
	executil.SetHostNSForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(sudoOriginal) })
	return func() []invocacion {
		b, err := os.ReadFile(log)
		if err != nil {
			return nil
		}
		out := []invocacion{}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			campos := strings.Fields(l)
			if len(campos) != 2 {
				continue
			}
			n, _ := strconv.Atoi(campos[0])
			ms, _ := strconv.ParseInt(campos[1], 10, 64)
			out = append(out, invocacion{N: n, Ms: ms})
		}
		return out
	}
}

type invocacion struct {
	N  int
	Ms int64
}

// ritmoDePrueba baja los tiempos a milisegundos para que un test pueda medir
// el ritmo real sin tardar minutos.
func ritmoDePrueba(t *testing.T, minB, maxB, minAlive time.Duration) {
	t.Helper()
	oMinB, oMaxB, oAlive := eventsMinBackoff, eventsMaxBackoff, eventsMinAlive
	eventsMinBackoff, eventsMaxBackoff, eventsMinAlive = minB, maxB, minAlive
	t.Cleanup(func() {
		eventsMinBackoff, eventsMaxBackoff, eventsMinAlive = oMinB, oMaxB, oAlive
	})
}

// Dos arranques fallidos no pueden dejar fuera el tercero, que es el que
// funciona: el caso del servicio que arranca antes que /dev/zfs.
func TestTrasDosFallosSigueIntentandolo(t *testing.T) {
	ritmoDePrueba(t, 20*time.Millisecond, 200*time.Millisecond, 50*time.Millisecond)
	registro := zpoolDeMentira(t, "fallo", "fallo", "vive:3") // 3 = 300 ms

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	hecho := make(chan struct{})
	go func() { NewEventsCollector(nil).Run(ctx); close(hecho) }()
	select {
	case <-hecho:
		if ctx.Err() == nil {
			t.Fatalf("Run() abandonó por su cuenta tras %d intentos; el colector quedaría "+
				"apagado hasta reiniciar el servicio", len(registro()))
		}
	case <-time.After(1500 * time.Millisecond):
		cancel()
		<-hecho
	}
	inv := registro()
	if len(inv) < 3 {
		t.Errorf("solo lo intentó %d veces; el tercer intento es el que funcionaba", len(inv))
	}
}

// Y si de verdad no está disponible, se sigue intentando al ritmo más lento en
// vez de abandonar, avisando una sola vez.
func TestNoAbandonaNuncaAunqueFalleSiempre(t *testing.T) {
	ritmoDePrueba(t, 20*time.Millisecond, 100*time.Millisecond, 50*time.Millisecond)
	registro := zpoolDeMentira(t, "fallo")

	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	t0 := time.Now()
	NewEventsCollector(nil).Run(ctx)
	if d := time.Since(t0); d < 600*time.Millisecond {
		t.Fatalf("Run() volvió a los %s con el contexto todavía vivo: abandonó", d.Round(time.Millisecond))
	}
	// Ni se rinde ni martillea: con el ritmo lento en 100 ms, en 700 ms salen
	// un puñado de intentos. Quedarse en el ritmo rápido sería lanzar un exec
	// cada 20 ms para siempre contra un comando que no está.
	n := len(registro())
	if n < 4 {
		t.Errorf("solo lo intentó %d veces en 700 ms con el ritmo lento en 100 ms", n)
	}
	if n > 14 {
		t.Errorf("lo intentó %d veces en 700 ms: no está aplicando el ritmo lento de 100 ms", n)
	}
}

// El backoff vuelve a empezar tras un proceso que ha estado vivo de verdad: un
// corte puntual no debe heredar la espera de la reconexión anterior.
func TestElBackoffSeReiniciaTrasUnArranqueSano(t *testing.T) {
	ritmoDePrueba(t, 20*time.Millisecond, 400*time.Millisecond, 30*time.Millisecond)
	// Dos fallos (el ritmo se va al máximo, 400 ms), luego uno que vive 100 ms
	// y a partir de ahí fallos otra vez.
	registro := zpoolDeMentira(t, "fallo", "fallo", "vive:1", "fallo")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	go NewEventsCollector(nil).Run(ctx)
	time.Sleep(1500 * time.Millisecond)
	cancel()

	inv := registro()
	if len(inv) < 4 {
		t.Fatalf("solo hubo %d invocaciones, hacen falta 4 para medir el intervalo", len(inv))
	}
	// Entre el arranque del tercero (vive 100 ms) y el del cuarto deben pasar
	// ~100 ms de vida + ~20 ms de espera. Sin reiniciar el backoff serían
	// ~100 + 400.
	hueco := inv[3].Ms - inv[2].Ms
	if hueco > 300 {
		t.Errorf("entre el intento sano y el siguiente pasaron %d ms; con el ritmo reiniciado "+
			"deberían ser ~120 (100 de vida + 20 de espera), no el máximo heredado", hueco)
	}
}
