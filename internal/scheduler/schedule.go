// schedule.go — formato propio de schedule del contrato:
//
//	hourly@:15            → cada hora en el minuto 15
//	daily@06:00           → cada día a las 06:00
//	weekly:sun@03:00      → cada domingo a las 03:00
//	monthly:1@02:00       → el día 1 de cada mes a las 02:00
//
// y cálculo de next_run. Horas en horario local del NAS.
package scheduler

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Schedule — un schedule parseado.
type Schedule struct {
	Kind     string // "hourly" | "daily" | "weekly" | "monthly"
	Minute   int
	Hour     int
	Weekday  time.Weekday // weekly
	MonthDay int          // monthly
	Raw      string
}

var weekdays = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday,
	"wed": time.Wednesday, "thu": time.Thursday, "fri": time.Friday,
	"sat": time.Saturday,
}

// ParseSchedule valida y parsea un schedule del contrato.
func ParseSchedule(raw string) (Schedule, error) {
	s := Schedule{Raw: raw}
	body, hm, found := strings.Cut(raw, "@")
	if !found {
		return s, fmt.Errorf("schedule inválido %q: falta '@'", raw)
	}
	kind, mod, _ := strings.Cut(body, ":")
	s.Kind = kind

	switch kind {
	case "hourly":
		// formato '@:MM' (hm puede venir ':15')
		m := strings.TrimPrefix(hm, ":")
		min, err := strconv.Atoi(m)
		if err != nil || min < 0 || min > 59 || strings.Contains(m, ":") {
			return s, fmt.Errorf("schedule inválido %q: minuto horario esperado ('hourly@:15')", raw)
		}
		s.Minute = min
	case "daily":
		h, m, err := parseHM(hm)
		if err != nil {
			return s, fmt.Errorf("schedule inválido %q: %v", raw, err)
		}
		s.Hour, s.Minute = h, m
	case "weekly":
		wd, ok := weekdays[mod]
		if !ok {
			return s, fmt.Errorf("schedule inválido %q: día semanal desconocido (sun..sat)", raw)
		}
		h, m, err := parseHM(hm)
		if err != nil {
			return s, fmt.Errorf("schedule inválido %q: %v", raw, err)
		}
		s.Weekday, s.Hour, s.Minute = wd, h, m
	case "monthly":
		d, err := strconv.Atoi(mod)
		if err != nil || d < 1 || d > 28 {
			return s, fmt.Errorf("schedule inválido %q: día del mes 1-28", raw)
		}
		h, m, err := parseHM(hm)
		if err != nil {
			return s, fmt.Errorf("schedule inválido %q: %v", raw, err)
		}
		s.MonthDay, s.Hour, s.Minute = d, h, m
	default:
		return s, fmt.Errorf("schedule inválido %q: tipo desconocido (hourly|daily|weekly|monthly)", raw)
	}
	return s, nil
}

// parseHM — 'HH:MM' → (h, m) validados.
func parseHM(s string) (int, int, error) {
	hs, ms, found := strings.Cut(s, ":")
	if !found {
		return 0, 0, fmt.Errorf("hora esperada 'HH:MM'")
	}
	h, err1 := strconv.Atoi(hs)
	m, err2 := strconv.Atoi(ms)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("hora fuera de rango")
	}
	return h, m, nil
}

// Next calcula la próxima ejecución estrictamente posterior a 'after'.
// Las horas del schedule se interpretan en horario local del NAS.
func (s Schedule) Next(after time.Time) time.Time {
	t := after.In(time.Local).Truncate(time.Minute).Add(time.Minute) // candidato base
	switch s.Kind {
	case "hourly":
		c := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), s.Minute, 0, 0, t.Location())
		if !c.After(after) {
			c = c.Add(time.Hour)
		}
		return c
	case "daily":
		c := time.Date(t.Year(), t.Month(), t.Day(), s.Hour, s.Minute, 0, 0, t.Location())
		if !c.After(after) {
			c = c.AddDate(0, 0, 1)
		}
		return c
	case "weekly":
		c := time.Date(t.Year(), t.Month(), t.Day(), s.Hour, s.Minute, 0, 0, t.Location())
		for !c.After(after) || c.Weekday() != s.Weekday {
			c = c.AddDate(0, 0, 1)
		}
		return c
	case "monthly":
		c := time.Date(t.Year(), t.Month(), s.MonthDay, s.Hour, s.Minute, 0, 0, t.Location())
		if !c.After(after) {
			c = c.AddDate(0, 1, 0)
		}
		return c
	}
	return t
}

// NextRun — helper exportado para el handler: próxima ejecución de un schedule
// dado su última base ('from' suele ser now o last_run).
func NextRun(raw string, from time.Time) (time.Time, error) {
	s, err := ParseSchedule(raw)
	if err != nil {
		return time.Time{}, err
	}
	return s.Next(from), nil
}

// maxRetentionDays — cota superior de la retención de snapshots, 100 años.
//
// No es un capricho: la retención acaba en 'time.Now().Add(-dur)' y
// time.Duration es un int64 de NANOsegundos, así que se queda sin rango a los
// ~292 años. Pasado ese punto la multiplicación desborda en silencio, la
// duración sale NEGATIVA y el corte se va al FUTURO, con lo que SnapshotPrune
// considera viejo todo lo que mira y borra hasta el último snapshot
// automático del dataset y de su árbol. O sea: cuanta más retención pedías,
// menos retenías. 100 años deja tres órdenes de magnitud de margen y está
// muy por encima de cualquier uso real.
const maxRetentionDays = 36500

// retentionUnits — días por unidad. 'w' está porque el desplegable de tareas
// ofrece '1 semana' desde siempre; sin ella, elegir esa opción devolvía 400.
var retentionUnits = map[byte]int{
	'd': 1,
	'w': 7,
	'm': 30,
	'y': 365,
}

// ParseRetention — '7d' (días), '1w' (semanas), '1m' (30 días), '1y' (365).
// El rango se valida en DÍAS, como entero, antes de construir la Duration:
// así el desbordamiento no es que se compruebe, es que no puede ocurrir.
func ParseRetention(s string) (time.Duration, error) {
	if s == "" {
		return 0, fmt.Errorf("retención vacía")
	}
	mult, ok := retentionUnits[s[len(s)-1]]
	if !ok {
		return 0, fmt.Errorf("retención inválida %q (unidad d|w|m|y)", s)
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("retención inválida %q (ej: 7d, 1w, 3m, 1y)", s)
	}
	// La comprobación va sobre el número de días, no sobre la Duration: si se
	// hiciera después de multiplicar, ya sería tarde.
	if n > maxRetentionDays/mult {
		return 0, fmt.Errorf("retención %q demasiado larga (máximo %d días)", s, maxRetentionDays)
	}
	return time.Duration(n*mult) * 24 * time.Hour, nil
}
