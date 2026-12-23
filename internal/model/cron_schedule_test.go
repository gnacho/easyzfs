// cron_schedule_test.go — lo que cron acepta y lo que no, medido contra el cron
// de verdad. Los casos de la tabla salen de ejecutar `crontab -T` con cronie
// 1.8.0, que es el mismo parser que usa el demonio, y los dos casos en los que
// esta app es MÁS estricta que cronie están marcados y razonados.
package model

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Horarios que cron acepta y la app tiene que dejar pasar. Rechazar uno de
// estos es romperle al administrador una periodicidad que funcionaba.
var cronValidos = []string{
	"@weekly", "@daily", "@hourly", "@midnight", "@monthly", "@yearly", "@annually",
	"0 3 * * *", "00 03 * * *", "0-59 3 * * *", "0 23 * * *",
	"0 3 1-31 * *", "0 3 31 feb *", "0 3 * jan-dec *", "0 3 * JAN *",
	"0 3 * * 0", "0 3 * * 7", "0 3 * * 07", "0 3 * * 007",
	"0 3 * * mon", "0 3 * * MON", "0 3 * * SUN", "0 3 * * mon-fri",
	"0 3 * * 0-7", "0 3 * * 1-7", "0 3 * * sun-sun", "0 3 * * sun-7",
	"0 3 * * 1-fri", "0 3 * * 5-fri", "0 3 * * mon-2", "0 3 * * sun,2-4",
	"*/1 3 * * *", "*/59 3 * * *", "0 3 1-5/2 * *", "0 3 * * */7",
	"0 3 * * mon-fri/2", "*,5 3 * * *", "0 3 * * *,*", "0 3 1 * 1",
	// Paso mayor que el rango: cron solo AVISA ("Warning: Step size 60 higher
	// than possible maximum of 59") y lo ejecuta una vez, al principio del
	// rango, que es justo lo que pedía quien escribió "*/60" en el minuto.
	"*/60 3 * * *", "0 3 */32 * *", "0 3 * */13 *", "0 3 * * */8", "5-5/2 3 * * *",
}

// Horarios que cron NO acepta. Dejar pasar uno de estos es escribir en el
// crontab una línea que cron descarta: la tarea deja de ejecutarse y la
// interfaz enseña tan tranquila el horario nuevo.
var cronInvalidos = []struct{ sched, porque string }{
	{"0 25 * * *", "hora 25"},
	{"0 24 * * *", "la hora llega hasta 23"},
	{"60 3 * * *", "el minuto llega hasta 59"},
	{"0 3 32 * *", "día del mes 32"},
	{"0 3 0 * *", "el día del mes empieza en 1"},
	{"0 3 * 13 *", "mes 13"},
	{"0 3 * 0 *", "el mes empieza en 1"},
	{"0 3 * * 8", "el día de la semana llega hasta 7"},
	{"0 3 * * lunes", "nombre en castellano"},
	{"0 3 * * monday", "cron solo entiende las tres primeras letras"},
	{"0 3 * january *", "cron solo entiende las tres primeras letras"},
	{"jan 3 * * *", "los nombres no valen en el minuto"},
	{"abc def ghi jkl mno", "nada de esto es un horario"},
	{"0-99 3 * * *", "el final del rango se sale"},
	{"5-1 3 * * *", "rango invertido"},
	{"0 3 * feb-jan *", "rango invertido con nombres"},
	{"0 3 * dec-jan *", "rango invertido con nombres"},
	{"0 3 * * fri-2", "rango invertido con nombres"},
	{"0 3 * * 7-sat", "rango invertido"},
	{"*/0 3 * * *", "paso cero"},
	{"0/5 3 * * *", "el paso no va detrás de un valor suelto"},
	{"5/2 3 * * *", "el paso no va detrás de un valor suelto"},
	{"*/2/3 3 * * *", "dos pasos"},
	{"0,,3 4 * * *", "elemento vacío"},
	{"0 3 * * 1,", "elemento vacío al final"},
	{"0- 3 * * *", "rango sin final"},
	{"0 3 ** * *", "dos asteriscos"},
	{"0 3 *-5 * *", "rango que empieza en asterisco"},
	{"0 3 * *", "cuatro campos"},
	{"0 3 * * * *", "seis campos"},
	{"", "vacío"},
	{"   ", "solo espacios"},
	{"@cadarato", "atajo que no existe"},
}

func TestValidCronScheduleAceptaLoQueCronAcepta(t *testing.T) {
	for _, s := range cronValidos {
		if err := ValidCronSchedule(s); err != nil {
			t.Errorf("rechaza %q, que cron acepta: %v", s, err)
		}
	}
}

func TestValidCronScheduleRechazaLoQueCronRechaza(t *testing.T) {
	for _, c := range cronInvalidos {
		err := ValidCronSchedule(c.sched)
		if err == nil {
			t.Errorf("acepta %q (%s); cron lo descarta y la tarea deja de correr", c.sched, c.porque)
			continue
		}
		// El mensaje es lo único que tiene el administrador para arreglarlo:
		// con "entrada inválida" a secas delante de cinco campos no se sabe
		// cuál está mal.
		if m := err.Error(); len(m) < 10 {
			t.Errorf("%q: mensaje inútil %q", c.sched, m)
		}
	}
}

// El mensaje tiene que señalar el campo, no solo decir que algo falla.
func TestValidCronScheduleDiceQueCampoFalla(t *testing.T) {
	casos := []struct{ sched, campo string }{
		{"0 25 * * *", "hora"},
		{"60 3 * * *", "minuto"},
		{"0 3 32 * *", "día del mes"},
		{"0 3 * 13 *", "mes"},
		{"0 3 * * 8", "día de la semana"},
		// Una coma de más no es un rango a medias: sin esta guarda el rechazo
		// llega igual, pero por el camino del rango y diciendo "falta un
		// extremo", que manda a buscar un guión que no existe.
		{"0,,30 3 * * *", "vacío"},
		{"0 3 * * 1,", "vacío"},
	}
	for _, c := range casos {
		err := ValidCronSchedule(c.sched)
		if err == nil {
			t.Fatalf("%q: no lo rechaza", c.sched)
		}
		if !strings.Contains(err.Error(), c.campo) {
			t.Errorf("%q: el error no dice el campo %q: %v", c.sched, c.campo, err)
		}
	}
}

// Aquí esta app es MÁS estricta que cronie a propósito, y conviene que se vea en
// un test para que nadie lo "arregle" sin leer por qué.
//
// cronie da la vuelta a la semana en un rango invertido del día de la semana
// (sat-sun = 6-0 lo trata como 6-7) y lo acepta. El cron de Debian, que es el de
// producción, no da error pero su bucle `for (i = num1; i <= num2; i += num3)`
// no marca ningún valor: la tarea NO SE EJECUTA NUNCA. Entre aceptar algo que
// en producción queda muerto y rechazarlo pidiendo "sat,sun", se rechaza.
func TestValidCronScheduleRechazaElWrapDeSemanaDeCronie(t *testing.T) {
	for _, s := range []string{"0 3 * * sat-sun", "0 3 * * 6-0"} {
		err := ValidCronSchedule(s)
		if err == nil {
			t.Errorf("acepta %q: en el cron de Debian eso no se ejecuta nunca", s)
			continue
		}
		// Y hay que decir cómo se escribe lo que el usuario quería.
		if !strings.Contains(err.Error(), ",") {
			t.Errorf("%q: el error no sugiere la lista equivalente: %v", s, err)
		}
	}
}

// @reboot lo entiende cron y esta app no, igual que antes de validar nada: no es
// una periodicidad y no tiene traducción a OnCalendar para la migración. Se fija
// en un test para que sea una decisión y no un descuido.
func TestValidCronScheduleNoAceptaReboot(t *testing.T) {
	if err := ValidCronSchedule("@reboot"); err == nil {
		t.Error("acepta @reboot: no es una periodicidad y no se puede migrar a un timer")
	}
}

// Un espacio de más entre campos no rompe nada (la línea se reescribe), pero un
// tabulador sí: el helper exige espacios y el error saldría del helper en vez de
// aquí, donde se puede explicar.
func TestValidCronScheduleEspaciosYTabuladores(t *testing.T) {
	if err := ValidCronSchedule("0  3   *  *  *"); err != nil {
		t.Errorf("rechaza espacios de más: %v", err)
	}
	if err := ValidCronSchedule("0\t3 * * *"); err == nil {
		t.Error("acepta un tabulador; el helper lo rechazaría después sin explicación")
	}
}

// ---------------------------------------------------------------------------
// Test diferencial contra el cron instalado. Es el único que mide de verdad en
// vez de repetir lo que ya se midió a mano: cualquier desacuerdo con el parser
// real sale aquí. No corre en CI (no hay cron instalado) ni en Debian (donde
// `crontab -T` no existe: es una extensión de cronie), así que la tabla de
// arriba sigue siendo lo que protege el caso en CI.
// ---------------------------------------------------------------------------

// Lo que cronie acepta y esta app rechaza a propósito, con el motivo. Todo lo
// demás que no cuadre es un fallo.
var masEstrictoQueCronie = map[string]string{
	"* * * * sat-sun": "cronie da la vuelta a la semana; en Debian la tarea no corre nunca",
	"* * * * 6-0":     "igual que sat-sun, con números",
}

func cronOracle(t *testing.T) func(string) bool {
	t.Helper()
	bin, err := exec.LookPath("crontab")
	if err != nil {
		t.Skip("sin crontab en el PATH: no hay con qué contrastar")
	}
	if out, err := exec.Command(bin, "-T", os.DevNull).CombinedOutput(); err != nil &&
		strings.Contains(string(out), "usage") {
		t.Skip("este crontab no tiene -T (es una extensión de cronie)")
	}
	dir := t.TempDir()
	return func(sched string) bool {
		f := filepath.Join(dir, "ct")
		if err := os.WriteFile(f, []byte(sched+" /bin/true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out, _ := exec.Command(bin, "-T", f).CombinedOutput()
		return strings.Contains(string(out), "No syntax issues")
	}
}

// Batería amplia: para cada campo, los valores que suelen romper un parser,
// montados en su posición con el resto en asterisco. Sale un número de casos que
// no se escribe a mano sin olvidarse de la mitad.
func casosDiferenciales() []string {
	piezas := [5][]string{
		{"0", "59", "60", "61", "*", "*/5", "*/59", "*/60", "*/0", "0-59", "0-60", "59-0", "5-5", "5-5/2", "0/5", "0,30", "0,,30", "0-", "-5", "**", "*-5", "*/2/3", "abc", "jan", "007"},
		{"0", "23", "24", "*", "*/23", "*/24", "0-23", "0-24", "23-0", "*/0", "12,18", "mon"},
		{"1", "31", "32", "0", "*", "*/30", "*/31", "1-31", "1-32", "31-1", "15,20", "feb"},
		{"1", "12", "13", "0", "*", "jan", "JAN", "dec", "january", "jan-dec", "dec-jan", "*/11", "*/12", "1-12", "1-13", "jan,dec", "jan-6"},
		{"0", "6", "7", "8", "*", "sun", "SUN", "sat", "monday", "mon-fri", "fri-mon", "sat-sun", "6-0", "sun-7", "7-sat", "*/7", "*/8", "0-7", "1-fri", "mon-fri/2", "sun,2-4"},
	}
	base := [5]string{"*", "*", "*", "*", "*"}
	var out []string
	for i, vals := range piezas {
		for _, v := range vals {
			c := base
			c[i] = v
			out = append(out, strings.Join(c[:], " "))
		}
	}
	return out
}

func TestValidCronScheduleCoincideConElCronInstalado(t *testing.T) {
	acepta := cronOracle(t)
	usadas := map[string]bool{}
	var discrepancias []string
	for _, s := range append(casosDiferenciales(), append(cronValidos, soloSchedules(cronInvalidos)...)...) {
		real := acepta(s)
		nuestro := ValidCronSchedule(s) == nil
		if real == nuestro {
			continue
		}
		if motivo, ok := masEstrictoQueCronie[s]; ok && real && !nuestro {
			usadas[s] = true
			continue // divergencia deliberada y razonada
		} else if ok {
			t.Errorf("%q: la excepción %q ya no hace falta (cron=%v, app=%v)", s, motivo, real, nuestro)
			continue
		}
		verbo := "acepta"
		if !nuestro {
			verbo = "rechaza"
		}
		discrepancias = append(discrepancias, fmt.Sprintf("  %-24q app=%s cron=%v (%v)",
			s, verbo, real, ValidCronSchedule(s)))
	}
	if len(discrepancias) > 0 {
		t.Errorf("la app y el cron instalado no dicen lo mismo en %d horarios:\n%s",
			len(discrepancias), strings.Join(discrepancias, "\n"))
	}
	// Una excepción que el bucle no llega a evaluar es una excepción que no
	// protege nada y que nadie va a retirar: si el caso sale de la batería, la
	// excepción tiene que salir con él.
	for s, motivo := range masEstrictoQueCronie {
		if !usadas[s] {
			t.Errorf("la excepción %q (%s) no la mide ningún caso de la batería", s, motivo)
		}
	}
}

func soloSchedules(cs []struct{ sched, porque string }) []string {
	var out []string
	for _, c := range cs {
		// El cron real no sabe de horarios vacíos: la línea quedaría sin
		// comando y el error sería otro.
		if strings.TrimSpace(c.sched) == "" {
			continue
		}
		out = append(out, c.sched)
	}
	return out
}

// Guardarraíl del propio arnés: si el oráculo deja de responder (crontab que no
// valida nada y siempre dice que sí) el test diferencial pasaría siempre.
func TestElOraculoDeCronRechazaAlgo(t *testing.T) {
	acepta := cronOracle(t)
	if acepta("0 99 * * *") {
		t.Fatal("el oráculo acepta una hora 99: no está validando, el test diferencial no mide nada")
	}
	if !acepta("0 3 * * *") {
		t.Fatal("el oráculo rechaza un horario trivial: está midiendo otra cosa")
	}
}
