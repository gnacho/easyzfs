// sysd_calendar_test.go — la traducción cron→OnCalendar de easyzfs-sysd, mirando
// CUÁNDO dispara el timer resultante y no solo si la expresión es válida. Lo
// único que validaba el helper era `systemd-analyze calendar`, que dice si la
// expresión se entiende, no si significa lo mismo que la línea de cron; por ahí
// se coló que una tarea migrada pasara de 64 ejecuciones al año a una (#292).
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// leer — contenido de un fichero de la raíz de prueba.
func leer(t *testing.T, raiz, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(raiz, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// onCalendarDe — las expresiones OnCalendar= del timer generado.
func onCalendarDe(t *testing.T, raiz, unidad string) []string {
	t.Helper()
	data := leer(t, raiz, "etc/systemd/system/"+unidad)
	var out []string
	for _, l := range strings.Split(data, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "OnCalendar="); ok {
			out = append(out, v)
		}
	}
	return out
}

var reIteracion = regexp.MustCompile(`(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2}:\d{2})`)

// disparos — las primeras n fechas de una expresión OnCalendar, según el propio
// systemd. El día de la semana se calcula aquí a partir de la fecha, para no
// depender de cómo lo escriba systemd-analyze.
func disparos(t *testing.T, expr string, n string) []time.Time {
	t.Helper()
	out, err := exec.Command("systemd-analyze", "calendar", "--iterations="+n, expr).CombinedOutput()
	if err != nil {
		t.Fatalf("systemd-analyze calendar %q: %v\n%s", expr, err, out)
	}
	var fechas []time.Time
	for _, l := range strings.Split(string(out), "\n") {
		// La primera iteración se imprime como "Next elapse:" y las demás como
		// "Iteration #N:". Cada una trae además la misma hora en UTC en la
		// línea siguiente; OnCalendar es hora local, así que esa no cuenta.
		if !strings.Contains(l, "Iteration #") && !strings.Contains(l, "Next elapse:") {
			continue
		}
		m := reIteracion.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		ts, err := time.Parse("2006-01-02 15:04:05", m[1]+" "+m[2])
		if err != nil {
			continue
		}
		fechas = append(fechas, ts)
	}
	if len(fechas) == 0 {
		t.Fatalf("ninguna fecha para %q:\n%s", expr, out)
	}
	return fechas
}

// Lo que no puede volver a pasar: `0 3 1 * 1` es "el día 1 de cada mes O todos
// los lunes" (cron une los dos campos cuando ninguno es '*'), y una sola
// expresión OnCalendar los CRUZA: solo los días 1 que caen en lunes. Se
// comprueba sobre los disparos de verdad: tiene que haber lunes que no son día
// 1, y días 1 que no son lunes.
func TestCronToTimerUneDiaDelMesYDiaDeSemana(t *testing.T) {
	raiz := sysdFixture(t, "mix", "0 3 1 * 1 root /usr/sbin/zpool scrub TheZBox\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/mix", "1", "scrub"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	exprs := onCalendarDe(t, raiz, "easyzfs-scrub.timer")
	if len(exprs) != 2 {
		t.Fatalf("%d líneas OnCalendar, quería 2 (la unión): %v", len(exprs), exprs)
	}

	var lunesQueNoSonDia1, dia1QueNoEsLunes bool
	for _, e := range exprs {
		for _, f := range disparos(t, e, "12") {
			if f.Hour() != 3 || f.Minute() != 0 {
				t.Errorf("%q dispara a las %02d:%02d, quería 03:00", e, f.Hour(), f.Minute())
			}
			switch {
			case f.Weekday() == time.Monday && f.Day() != 1:
				lunesQueNoSonDia1 = true
			case f.Day() == 1 && f.Weekday() != time.Monday:
				dia1QueNoEsLunes = true
			}
		}
	}
	if !lunesQueNoSonDia1 {
		t.Error("no dispara ningún lunes que no sea día 1: se perdió la mitad 'todos los lunes'")
	}
	if !dia1QueNoEsLunes {
		t.Error("no dispara ningún día 1 que no sea lunes: se perdió la mitad 'el día 1'")
	}
}

// `0-7` en cron es la semana entera, porque 0 y 7 son los dos domingo. Copiando
// el rango salía `Sun..Sun`, que systemd normaliza a `Sun`: de diario a semanal.
func TestCronToTimerRangoDeSemanaCompleta(t *testing.T) {
	raiz := sysdFixture(t, "diario", "0 4 * * 0-7 root /usr/local/bin/diario.sh\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/diario", "1", "diario"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	exprs := onCalendarDe(t, raiz, "easyzfs-diario.timer")
	if len(exprs) != 1 {
		t.Fatalf("%d líneas OnCalendar, quería 1: %v", len(exprs), exprs)
	}
	dias := map[time.Weekday]bool{}
	for _, f := range disparos(t, exprs[0], "7") {
		dias[f.Weekday()] = true
	}
	if len(dias) != 7 {
		t.Errorf("dispara %d días distintos de la semana en 7 iteraciones, quería 7 (es diario): %v", len(dias), exprs)
	}
}

// Un rango normal se conserva: de lunes a viernes, y ni sábado ni domingo.
func TestCronToTimerRangoDeDiasLaborables(t *testing.T) {
	raiz := sysdFixture(t, "labor", "0 5 * * 1-5 root /usr/local/bin/laborables.sh\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/labor", "1", "labor"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	exprs := onCalendarDe(t, raiz, "easyzfs-labor.timer")
	if len(exprs) != 1 {
		t.Fatalf("%d líneas OnCalendar, quería 1: %v", len(exprs), exprs)
	}
	dias := map[time.Weekday]bool{}
	for _, f := range disparos(t, exprs[0], "10") {
		dias[f.Weekday()] = true
	}
	if dias[time.Saturday] || dias[time.Sunday] {
		t.Errorf("dispara en fin de semana: %v", exprs)
	}
	if len(dias) != 5 {
		t.Errorf("dispara %d días distintos, quería 5 (lunes a viernes): %v", len(dias), exprs)
	}
}

// En cron, 0 y 7 son los dos domingo. Escrito como 7, el índice se sale de la
// semana: si se usa sin normalizar, el conjunto de días queda vacío, no hay día
// de semana que poner y el trabajo pasa a dispararse TODOS los días.
func TestCronToTimerDomingoComoSieteYComoCero(t *testing.T) {
	for nombre, campo := range map[string]string{"como 7": "7", "como 0": "0"} {
		t.Run(nombre, func(t *testing.T) {
			raiz := sysdFixture(t, "dom", "0 6 * * "+campo+" root /usr/local/bin/domingo.sh\n")
			if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/dom", "1", "dom"); err != nil {
				t.Fatalf("cron-to-timer: %v\n%s", err, out)
			}
			exprs := onCalendarDe(t, raiz, "easyzfs-dom.timer")
			if len(exprs) != 1 {
				t.Fatalf("%d líneas OnCalendar, quería 1: %v", len(exprs), exprs)
			}
			for _, f := range disparos(t, exprs[0], "4") {
				if f.Weekday() != time.Sunday {
					t.Errorf("dispara en %v, quería solo domingos: %v", f.Weekday(), exprs)
				}
			}
		})
	}
}

// Un rango al revés no se adivina: cron tampoco lo acepta, y aquí la
// alternativa sería inventarse qué quería decir el usuario.
func TestCronToTimerRechazaRangoInvertido(t *testing.T) {
	raiz := sysdFixture(t, "raro", "0 5 * * 5-1 root /usr/local/bin/raro.sh\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/raro", "1", "raro"); err == nil {
		t.Fatalf("aceptó un rango invertido:\n%s", out)
	}
}
