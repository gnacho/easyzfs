// cron_schedule.go — validación de un horario de crontab contra lo que cron
// acepta de verdad, no contra los caracteres que lo componen.
//
// Vive aquí, junto a ParseCronLine, porque el horario que se valida es el que
// se va a escribir en el fichero que lee el colector: si la validación y el
// parseo vivieran en sitios distintos podrían dejar de entender lo mismo.
//
// Lo que había antes era una clase de caracteres (`[0-9A-Za-z*,/-]`), y eso deja
// pasar `0 25 * * *`, `60 3 * * *`, `0 3 32 * *` o `abc def ghi jkl mno`. Cron
// descarta la entrada que no entiende y SIGUE con el resto del fichero
// (cronie/src/user.c:145-149: load_entry devuelve NULL y se salta esa línea),
// así que no se cae nada: solo deja de ejecutarse la tarea que se acaba de
// editar, que es justamente la que nadie está mirando.
//
// La semántica está medida contra el cron instalado (cronie 1.8.0, `crontab -T`,
// el mismo parser que usa el demonio) y contrastada con el fuente de Debian
// (vixie, src/entry.c) porque es el cron de producción. Donde los dos difieren
// manda el que deja la tarea muerta: ver rango invertido más abajo.
package model

import (
	"fmt"
	"strconv"
	"strings"
)

// cronShortcuts — los @atajos que cron entiende. Deliberadamente SIN @reboot:
// esta app ofrece periodicidades, y "al arrancar" no lo es; aceptarlo aquí
// implicaría poder convertirlo a OnCalendar en la migración, que no tiene
// traducción. Era también lo que se aceptaba antes de esta validación.
var cronShortcuts = map[string]bool{
	"@yearly": true, "@annually": true, "@monthly": true,
	"@weekly": true, "@daily": true, "@midnight": true, "@hourly": true,
}

// cronMonths / cronDows — los nombres que cron acepta, que son EXACTAMENTE las
// tres primeras letras y nada más: "mon" vale y "monday" no ("bad day-of-week",
// medido). La comparación es sin distinguir mayúsculas ("MON" vale).
var cronMonths = map[string]int{
	"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6,
	"jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12,
}

var cronDows = map[string]int{
	"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6,
}

// cronField — un campo del horario: su nombre para el mensaje de error, el
// rango que cron admite y los nombres, si los admite.
//
// El día de la semana llega hasta 7 porque el domingo se puede escribir 0 o 7
// (man 5 crontab). Los nombres solo existen en mes y día de la semana: "jan 3
// * * *" es "bad minute", no un enero.
type cronField struct {
	label string
	low   int
	high  int
	names map[string]int
}

var cronFields = [5]cronField{
	{label: "minuto", low: 0, high: 59},
	{label: "hora", low: 0, high: 23},
	{label: "día del mes", low: 1, high: 31},
	{label: "mes", low: 1, high: 12, names: cronMonths},
	{label: "día de la semana", low: 0, high: 7, names: cronDows},
}

// ValidCronSchedule — error si cron no fuese a entender este horario, nil si lo
// acepta. El error dice qué campo y por qué, porque "entrada inválida" a secas
// ante un horario de cinco campos no le dice al administrador dónde mirar.
func ValidCronSchedule(s string) error {
	if cronShortcuts[strings.ToLower(s)] {
		return nil
	}
	if strings.HasPrefix(s, "@") {
		return fmt.Errorf("atajo de cron no reconocido: %q", s)
	}
	// Separadores raros: cron tolera tabuladores entre campos, pero la línea
	// la reescribe esta app y el helper exige espacios, así que un tabulador
	// aquí acabaría en un error del helper en vez de en un aviso claro.
	if strings.ContainsAny(s, "\t\n\v\f\r") {
		return fmt.Errorf("el horario debe llevar los campos separados por espacios")
	}
	campos := strings.Split(strings.TrimSpace(s), " ")
	// Un espacio de más entre campos no es motivo para rechazar nada: se
	// escribe normalizado de todas formas.
	var limpios []string
	for _, c := range campos {
		if c != "" {
			limpios = append(limpios, c)
		}
	}
	if len(limpios) != 5 {
		return fmt.Errorf("el horario debe tener 5 campos o ser un @atajo, tiene %d: %q", len(limpios), s)
	}
	for i, campo := range limpios {
		if err := validCronField(campo, cronFields[i]); err != nil {
			return fmt.Errorf("%s: %w", cronFields[i].label, err)
		}
	}
	return nil
}

// validCronField — un campo entero: una lista de elementos separados por comas.
func validCronField(campo string, f cronField) error {
	for _, item := range strings.Split(campo, ",") {
		if item == "" {
			// "0,,3" y "1," son "bad minute"/"bad day-of-week" en cron.
			return fmt.Errorf("elemento vacío en %q", campo)
		}
		if err := validCronItem(item, f); err != nil {
			return err
		}
	}
	return nil
}

// validCronItem — un elemento suelto: `*`, un valor, un rango `a-b`, y
// opcionalmente un paso `/n` detrás de `*` o de un rango.
//
// El paso NO se admite detrás de un valor suelto: "0/5 * * * *" es "bad minute"
// (medido). Quien escribe eso quiere "*/5", y aceptarlo callando lo dejaría sin
// ejecutar.
func validCronItem(item string, f cronField) error {
	base, paso, hayPaso := strings.Cut(item, "/")
	if hayPaso && strings.Contains(paso, "/") {
		return fmt.Errorf("más de un paso en %q", item)
	}

	var ini, fin int
	esRango := false
	switch {
	case base == "*":
		ini, fin, esRango = f.low, f.high, true
	case strings.Contains(base, "-"):
		a, b, _ := strings.Cut(base, "-")
		var err error
		if ini, err = cronValue(a, f); err != nil {
			return err
		}
		if fin, err = cronValue(b, f); err != nil {
			return err
		}
		// Rango invertido. Aquí los dos cron se portan distinto y manda el
		// que deja la tarea muerta: Debian (vixie, src/entry.c) no da error,
		// pero su bucle `for (i = num1; i <= num2; i += num3)` no marca
		// ningún valor y la tarea NO SE EJECUTA NUNCA; cronie descarta la
		// entrada ("bad day-of-week"), con el mismo resultado. cronie sí
		// acepta "sat-sun" dando la vuelta a la semana (6-0 → 6-7), y aun así
		// se rechaza: en el cron de producción eso es una tarea muerta.
		if ini > fin {
			return fmt.Errorf("rango invertido %q: el final es anterior al inicio (prueba %q)",
				base, b+","+a)
		}
		esRango = true
	default:
		v, err := cronValue(base, f)
		if err != nil {
			return err
		}
		ini, fin = v, v
	}

	if !hayPaso {
		return nil
	}
	_ = fin // el rango solo hacía falta para saber si el paso está permitido
	if !esRango {
		return fmt.Errorf("el paso solo va detrás de * o de un rango, no de un valor suelto (%q); para \"cada %s\" se escribe */%s", item, paso, paso)
	}
	n, err := strconv.Atoi(paso)
	if err != nil || paso == "" {
		return fmt.Errorf("paso no numérico en %q", item)
	}
	if n < 1 {
		// Un paso de 0 sí es un error de verdad: "bad minute" en cronie y, en
		// Debian, un bucle que no avanza nunca.
		return fmt.Errorf("el paso debe ser 1 o más (%q)", item)
	}
	// Un paso MAYOR que el rango no se rechaza, aunque lo parezca a primera
	// vista. cronie lo da por bueno con un aviso ("Warning: Step size 60 higher
	// than possible maximum of 59" y acto seguido "No syntax issues were
	// found", medido) y Debian ni lo mira: los dos acaban disparando una sola
	// vez, al principio del rango. Es decir, "*/60" en el minuto ejecuta a y
	// solo a la hora en punto, que es lo que quería quien lo escribió.
	// Rechazarlo rompería horarios que hoy funcionan a cambio de nada.
	return nil
}

// cronValue — un extremo: un número o un nombre, si el campo los admite.
func cronValue(v string, f cronField) (int, error) {
	if v == "" {
		return 0, fmt.Errorf("falta un extremo del rango")
	}
	if f.names != nil {
		if n, ok := f.names[strings.ToLower(v)]; ok {
			return n, nil
		}
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		if f.names != nil {
			return 0, fmt.Errorf("%q no es un número ni un nombre de los que cron entiende (tres letras)", v)
		}
		return 0, fmt.Errorf("%q no es un número", v)
	}
	if n < f.low || n > f.high {
		return 0, fmt.Errorf("%d fuera de rango (%d-%d)", n, f.low, f.high)
	}
	return n, nil
}
