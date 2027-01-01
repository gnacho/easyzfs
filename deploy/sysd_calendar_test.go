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

// diasDe — los días del mes en los que dispara una expresión.
func diasDe(t *testing.T, expr string, iteraciones string) map[int]bool {
	t.Helper()
	out := map[int]bool{}
	for _, f := range disparos(t, expr, iteraciones) {
		out[f.Day()] = true
	}
	return out
}

// migrarUna — migra la línea 1 de un /etc/cron.d de una sola línea y devuelve
// las expresiones OnCalendar del timer.
func migrarUna(t *testing.T, linea string) []string {
	t.Helper()
	raiz := sysdFixture(t, "uno", linea+"\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/uno", "1", "uno"); err != nil {
		t.Fatalf("cron-to-timer %q: %v\n%s", linea, err, out)
	}
	return onCalendarDe(t, raiz, "easyzfs-uno.timer")
}

// Minuto y hora empiezan en 0, día del mes y mes empiezan en 1. Traducir `*/n`
// contando desde 0 en un campo que empieza en 1 da una expresión que systemd
// rechaza, así que estas entradas no se podían migrar (#294).
func TestCronToTimerPasoEnCamposQueEmpiezanEnUno(t *testing.T) {
	// cron: */2 en día del mes = 1,3,5,…,31
	exprs := migrarUna(t, "0 0 */2 * * root /usr/local/bin/cada-dos-dias.sh")
	if len(exprs) != 1 {
		t.Fatalf("%d expresiones: %v", len(exprs), exprs)
	}
	// 17 disparos pasan siempre por un día 1, se ejecute el día que se ejecute
	dias := diasDe(t, exprs[0], "17")
	for d := range dias {
		if d%2 == 0 {
			t.Errorf("dispara el día %d, que es par: %v", d, exprs)
		}
	}
	if !dias[1] {
		t.Errorf("no dispara el día 1, que es donde empieza el ciclo en cron: %v", exprs)
	}

	// cron: */3 en mes = enero, abril, julio, octubre
	exprs = migrarUna(t, "0 3 1 */3 * root /usr/local/bin/trimestral.sh")
	meses := map[time.Month]bool{}
	for _, f := range disparos(t, exprs[0], "4") {
		meses[f.Month()] = true
		if f.Day() != 1 {
			t.Errorf("dispara el día %d, quería el 1: %v", f.Day(), exprs)
		}
	}
	for m := range meses {
		if (int(m)-1)%3 != 0 {
			t.Errorf("dispara en %v, que no es trimestre desde enero: %v", m, exprs)
		}
	}
}

// Un campo es una LISTA. Tratándolo como un solo elemento, `1-5,10-15` salía
// como `1-5,10..5,10-15` y no se podía migrar (#294).
func TestCronToTimerListaDeVariosRangos(t *testing.T) {
	exprs := migrarUna(t, "0 3 1-5,10-15 * * root /usr/local/bin/dos-rangos.sh")
	dias := diasDe(t, exprs[0], "12")
	var tramo1, tramo2 bool
	for d := range dias {
		switch {
		case d >= 1 && d <= 5:
			tramo1 = true
		case d >= 10 && d <= 15:
			tramo2 = true
		default:
			t.Errorf("dispara el día %d, fuera de 1-5 y 10-15: %v", d, exprs)
		}
	}
	if !tramo1 || !tramo2 {
		t.Errorf("falta un tramo (1-5: %v, 10-15: %v): %v", tramo1, tramo2, exprs)
	}
}

// Rango con paso: cron 1-5/2 son los días 1, 3 y 5.
func TestCronToTimerRangoConPaso(t *testing.T) {
	exprs := migrarUna(t, "0 2 1-5/2 * * root /usr/local/bin/rango-paso.sh")
	for d := range diasDe(t, exprs[0], "6") {
		if d != 1 && d != 3 && d != 5 {
			t.Errorf("dispara el día %d, quería 1, 3 o 5: %v", d, exprs)
		}
	}
}

// La semana de cron empieza en domingo y la de systemd en lunes, así que
// traducir @weekly por el atajo homónimo movía el trabajo un día entero.
func TestCronToTimerSemanalEsDomingo(t *testing.T) {
	exprs := migrarUna(t, "@weekly root /usr/local/bin/semanal.sh")
	if len(exprs) != 1 {
		t.Fatalf("%d expresiones: %v", len(exprs), exprs)
	}
	for _, f := range disparos(t, exprs[0], "3") {
		if f.Weekday() != time.Sunday {
			t.Errorf("@weekly dispara en %v, quería domingo: %v", f.Weekday(), exprs)
		}
		if f.Hour() != 0 || f.Minute() != 0 {
			t.Errorf("@weekly dispara a las %02d:%02d, quería 00:00: %v", f.Hour(), f.Minute(), exprs)
		}
	}
}

// Los otros cuatro atajos sí coinciden entre cron y systemd, y tienen que
// seguir coincidiendo.
func TestCronToTimerRestoDeAtajos(t *testing.T) {
	casos := map[string]func(*testing.T, time.Time, []string){
		"@daily": func(t *testing.T, f time.Time, e []string) {
			if f.Hour() != 0 || f.Minute() != 0 {
				t.Errorf("@daily a las %02d:%02d: %v", f.Hour(), f.Minute(), e)
			}
		},
		"@monthly": func(t *testing.T, f time.Time, e []string) {
			if f.Day() != 1 || f.Hour() != 0 {
				t.Errorf("@monthly el día %d a las %02d: %v", f.Day(), f.Hour(), e)
			}
		},
		"@yearly": func(t *testing.T, f time.Time, e []string) {
			if f.Month() != time.January || f.Day() != 1 || f.Hour() != 0 {
				t.Errorf("@yearly el %v %d a las %02d: %v", f.Month(), f.Day(), f.Hour(), e)
			}
		},
		"@hourly": func(t *testing.T, f time.Time, e []string) {
			if f.Minute() != 0 {
				t.Errorf("@hourly en el minuto %d: %v", f.Minute(), e)
			}
		},
	}
	for atajo, comprueba := range casos {
		t.Run(atajo, func(t *testing.T) {
			exprs := migrarUna(t, atajo+" root /usr/local/bin/x.sh")
			if len(exprs) != 1 {
				t.Fatalf("%d expresiones: %v", len(exprs), exprs)
			}
			for _, f := range disparos(t, exprs[0], "3") {
				comprueba(t, f, exprs)
			}
		})
	}
}

// Minuto y hora sí empiezan en 0: `*/15` son los minutos 0, 15, 30 y 45, y
// contar desde 1 los correría a 1, 16, 31 y 46.
func TestCronToTimerPasoEnMinutos(t *testing.T) {
	exprs := migrarUna(t, "*/15 * * * * root /usr/local/bin/cada-cuarto.sh")
	if len(exprs) != 1 {
		t.Fatalf("%d expresiones: %v", len(exprs), exprs)
	}
	vistos := map[int]bool{}
	for _, f := range disparos(t, exprs[0], "8") {
		if f.Minute()%15 != 0 {
			t.Errorf("dispara en el minuto %d, quería múltiplos de 15 desde 0: %v", f.Minute(), exprs)
		}
		vistos[f.Minute()] = true
	}
	if !vistos[0] {
		t.Errorf("no dispara en el minuto 0: %v", exprs)
	}
}

// Lo mismo en horas: `0 */6 * * *` son las 0, 6, 12 y 18.
func TestCronToTimerPasoEnHoras(t *testing.T) {
	exprs := migrarUna(t, "0 */6 * * * root /usr/local/bin/cada-seis-horas.sh")
	vistos := map[int]bool{}
	for _, f := range disparos(t, exprs[0], "5") {
		if f.Hour()%6 != 0 || f.Minute() != 0 {
			t.Errorf("dispara a las %02d:%02d: %v", f.Hour(), f.Minute(), exprs)
		}
		vistos[f.Hour()] = true
	}
	if len(vistos) < 2 {
		t.Errorf("solo dispara a una hora distinta en 5 iteraciones: %v", exprs)
	}
}
