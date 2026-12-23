// events_retry_test.go — el colector de eventos no puede abandonar (#326).
//
// Lo que no puede volver a pasar: tras dos arranques que morían en menos de 3
// segundos, Run() se salía del bucle y no volvía a intentarlo jamás. Medido con
// un zpool que fallaba dos veces y habría funcionado a la tercera: Run() volvía
// a los 5,06 s y el colector quedaba apagado hasta reiniciar el servicio, con
// las alertas por eventos de ZFS (checksum, io, vdev) perdidas en silencio.
//
// La decisión del ritmo se comprueba sobre el tipo 'ritmo', sin relojes ni
// procesos: la primera versión de este fichero medía huecos de tiempo de pared
// entre invocaciones reales y era doblemente mala, porque fallaba en el CI
// (939 ms donde esperaba 120) y porque para poder tocar el ritmo convertía unas
// constantes en variables globales que la goroutine de Run leía a la vez: data
// race cazado por 'go test -race'.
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

// --- La decisión del ritmo, sin relojes ---------------------------------

// Dos arranques fallidos pasan al ritmo lento y avisan UNA vez, pero el bucle
// no termina nunca: siempre hay una espera que devolver.
func TestRitmoNoAbandonaYAvisaUnaSolaVez(t *testing.T) {
	r := nuevoRitmo(5*time.Second, 2*time.Minute, 3*time.Second)
	fallo := time.Second // menos que minAlive

	if esp, avisar := r.tras(fallo); esp != 5*time.Second || avisar {
		t.Errorf("1er fallo: espera %s avisar=%v; esperaba 5s sin aviso", esp, avisar)
	}
	esp, avisar := r.tras(fallo)
	if esp != 2*time.Minute || !avisar {
		t.Errorf("2º fallo: espera %s avisar=%v; esperaba el ritmo lento (2m) y un aviso", esp, avisar)
	}
	// Y a partir de ahí, para siempre: ritmo lento y sin repetir la línea.
	for i := range 50 {
		esp, avisar := r.tras(fallo)
		if esp != 2*time.Minute {
			t.Fatalf("fallo %d: espera %s; el ritmo lento es la cota, no un paso intermedio", i+3, esp)
		}
		if avisar {
			t.Fatalf("fallo %d: vuelve a avisar; la línea se repetiría cada %s para siempre", i+3, esp)
		}
	}
}

// Un proceso que ha estado vivo de verdad reinicia el ritmo: un corte puntual
// no debe heredar la espera de la reconexión anterior.
func TestRitmoSeReiniciaTrasUnArranqueSano(t *testing.T) {
	r := nuevoRitmo(5*time.Second, 2*time.Minute, 3*time.Second)
	r.tras(time.Second)
	r.tras(time.Second) // ya en el ritmo lento
	if esp, _ := r.tras(4 * time.Hour); esp != 5*time.Second {
		t.Errorf("tras 4 h vivo la espera es %s; con el ritmo reiniciado debe ser el mínimo (5s)", esp)
	}
	if r.badStarts != 0 || r.avisado {
		t.Errorf("tras un arranque sano quedan badStarts=%d avisado=%v; deberían estar a cero",
			r.badStarts, r.avisado)
	}
	// Y el siguiente fallo vuelve a empezar por el mínimo, no por el máximo.
	if esp, _ := r.tras(time.Second); esp != 5*time.Second {
		t.Errorf("el fallo siguiente espera %s; esperaba el mínimo otra vez", esp)
	}
}

// Un fallo AISLADO (el proceso llevaba horas vivo y se cae una vez) no puede
// irse al ritmo lento: serían dos minutos sin seguir los eventos de ZFS por un
// corte puntual.
func TestUnFalloAisladoNoSeVaAlRitmoLento(t *testing.T) {
	r := nuevoRitmo(5*time.Second, 2*time.Minute, 3*time.Second)
	for i := range 10 {
		if esp, _ := r.tras(4 * time.Hour); esp != 5*time.Second {
			t.Fatalf("vuelta %d, arranque sano: espera %s, esperaba el mínimo", i, esp)
		}
		if esp, avisar := r.tras(time.Second); esp != 5*time.Second || avisar {
			t.Fatalf("vuelta %d, fallo aislado: espera %s avisar=%v; esperaba 5s sin aviso",
				i, esp, avisar)
		}
	}
}

// --- El bucle, con procesos de verdad -----------------------------------

// zpoolDeMentira instala en el PATH un 'zpool' que cuenta sus invocaciones y se
// comporta según el guion: "fallo" sale al instante, "vive:<décimas>" espera y
// sale con error. El último tramo del guion se repite para siempre.
func zpoolDeMentira(t *testing.T, guion ...string) (intentos func() int) {
	t.Helper()
	dir := t.TempDir()
	cuenta := filepath.Join(dir, "n")
	casos := make([]string, 0, len(guion))
	for i, g := range guion {
		if g == "fallo" {
			casos = append(casos, "  "+strconv.Itoa(i+1)+") ;;")
			continue
		}
		casos = append(casos, "  "+strconv.Itoa(i+1)+") sleep 0."+strings.TrimPrefix(g, "vive:")+" ;;")
	}
	porDefecto := "  *) ;;"
	if ultimo := guion[len(guion)-1]; strings.HasPrefix(ultimo, "vive:") {
		porDefecto = "  *) sleep 0." + strings.TrimPrefix(ultimo, "vive:") + " ;;"
	}
	stub := "#!/bin/sh\n" +
		// Escritura atómica (tmp + mv): con 'echo > fichero' el SIGKILL final de
		// matarGrupo podía caer entre el vaciado y la escritura y dejar el
		// contador vacío, que intentos() leía como 0 (medido: 16 de 3000).
		"n=$(cat " + cuenta + " 2>/dev/null || echo 0); n=$((n+1)); echo $n > " + cuenta + ".$$ && mv " + cuenta + ".$$ " + cuenta + "\n" +
		"case $n in\n" + strings.Join(casos, "\n") + "\n" + porDefecto + "\nesac\n" +
		"exit 1\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	// La decisión de sudo se toma al cargar el paquete, así que una variable de
	// entorno puesta aquí llega tarde: sin esto el stub ni se ejecuta, porque
	// lo que falla es el 'sudo -n' de delante.
	sudoOriginal := executil.SudoEnabled()
	executil.SetSudoForTest(false)
	executil.SetHostNSForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(sudoOriginal) })
	return func() int {
		b, err := os.ReadFile(cuenta)
		if err != nil {
			return 0
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		return n
	}
}

// colectorRapido — un colector con el ritmo en milisegundos, fijado antes de
// arrancar la goroutine (el campo no se vuelve a tocar, así que no hay carrera).
func colectorRapido(minB, maxB, minAlive time.Duration) *EventsCollector {
	c := NewEventsCollector(nil)
	c.ritmo = nuevoRitmo(minB, maxB, minAlive)
	return c
}

// Dos arranques fallidos no pueden dejar fuera el tercero, que es el que
// funciona: el caso del servicio que arranca antes que /dev/zfs.
func TestTrasDosFallosSigueIntentandolo(t *testing.T) {
	intentos := zpoolDeMentira(t, "fallo", "fallo", "vive:3")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	hecho := make(chan struct{})
	go func() {
		colectorRapido(5*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond).Run(ctx)
		close(hecho)
	}()

	// Se espera a que llegue al tercer intento, sin medir cuánto tarda: en el
	// CI, con -race, lanzar un /bin/sh cuesta mucho más que en local.
	plazo := time.After(5 * time.Second)
	for intentos() < 3 {
		select {
		case <-hecho:
			t.Fatalf("Run() abandonó por su cuenta tras %d intentos; el colector quedaría "+
				"apagado hasta reiniciar el servicio", intentos())
		case <-plazo:
			t.Fatalf("en 5 s solo lo intentó %d veces; el tercer intento es el que funcionaba", intentos())
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	cancel()
	<-hecho
}

// Y si de verdad no está disponible, se sigue intentando en vez de abandonar.
func TestNoAbandonaNuncaAunqueFalleSiempre(t *testing.T) {
	intentos := zpoolDeMentira(t, "fallo")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	t0 := time.Now()
	colectorRapido(5*time.Millisecond, 20*time.Millisecond, 50*time.Millisecond).Run(ctx)

	if d := time.Since(t0); d < 1500*time.Millisecond {
		t.Fatalf("Run() volvió a los %s con el contexto todavía vivo: abandonó", d.Round(time.Millisecond))
	}
	if n := intentos(); n < 4 {
		t.Errorf("solo lo intentó %d veces en 2 s; no está reintentando", n)
	}
}
