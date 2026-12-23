// zfstime_test.go — las fechas de zpool status se leen o se declaran
// desconocidas, pero no se inventan, y se interpretan en la zona del host
// (#252). Las cadenas de aquí están copiadas de citadel-01 (zfs-2.4.4-pve1),
// no escritas a mano.
package collectors

import (
	"os"
	"testing"
	"time"

	"easyzfs/internal/model"
)

// withTZ fija la zona con la que se leen las fechas de zpool durante el test. Es lo que hace falta
// para que esto no dependa de la máquina: la primera versión pasaba en un
// equipo en CET y fallaba en el CI, que corre en UTC.
func withTZ(t *testing.T, name string) {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("sin tzdata para %s: %v", name, err)
	}
	// No se toca time.Local: es global y reasignarla es una carrera con
	// cualquier goroutine que llame a time.Now() (#402).
	prev := zfsTimeLoc.Swap(loc)
	t.Cleanup(func() { zfsTimeLoc.Store(prev) })
}

func TestParseZfsTimeReadsWhatZpoolEmits(t *testing.T) {
	withTZ(t, "Europe/Madrid")
	// El mismo instante en los tres formatos que produce zpool 2.4, en un
	// host en CET: las 17:56 de pared son las 16:56 UTC.
	want := time.Date(2026, time.December, 13, 16, 56, 43, 0, time.UTC)
	cases := map[string]string{
		"texto (ctime, sin zona)":     "Sun Dec 13 17:56:43 2026",
		"JSON con LC_ALL=C":           "Sun Dec 13 17:56:43 CET 2026",
		"JSON con locale de 12 horas": "Sun Dec 13 05:56:43 PM CET 2026",
		"zona numérica":               "Sun Dec 13 17:56:43 +0100 2026",
	}
	for name, in := range cases {
		got := parseZfsTime(in)
		if got.IsZero() {
			t.Errorf("%s: no se parseó %q", name, in)
			continue
		}
		if !got.Equal(want) {
			t.Errorf("%s: %q -> %s, esperaba %s", name, in, got.Format(time.RFC3339), want.Format(time.RFC3339))
		}
	}
}

// La zona del host manda, y la abreviatura de la cadena no se usa para
// resolverla: time.Parse solo sabe hacerlo cuando coincide con la local, así
// que un servidor en UTC leía "CET" como desplazamiento cero y se iba una hora.
func TestParseZfsTimeUsesTheHostZone(t *testing.T) {
	const in = "Sun Dec 13 17:56:43 CET 2026" // hora de pared del host
	for _, tc := range []struct {
		tz   string
		want time.Time
	}{
		{"UTC", time.Date(2026, time.December, 13, 17, 56, 43, 0, time.UTC)},
		{"Europe/Madrid", time.Date(2026, time.December, 13, 16, 56, 43, 0, time.UTC)},
		{"America/New_York", time.Date(2026, time.December, 13, 22, 56, 43, 0, time.UTC)},
	} {
		t.Run(tc.tz, func(t *testing.T) {
			withTZ(t, tc.tz)
			if got := parseZfsTime(in); !got.Equal(tc.want) {
				t.Errorf("con TZ=%s: %q -> %s, esperaba %s",
					tc.tz, in, got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
			}
		})
	}
}

// Las 12 horas importan de verdad: a las 5 de la tarde, "05:56:43 PM" leído
// como 24 horas daría las 5 de la MAÑANA, doce horas antes.
func TestParseZfsTimeHandlesAfternoon(t *testing.T) {
	withTZ(t, "Europe/Madrid")
	got := parseZfsTime("Sun Dec 13 05:56:43 PM CET 2026")
	if got.IsZero() {
		t.Fatal("no se parseó la variante de 12 horas")
	}
	if want := time.Date(2026, time.December, 13, 16, 56, 43, 0, time.UTC); !got.Equal(want) {
		t.Errorf("-> %s, esperaba %s (las 17:56 CET)", got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// Lo que no se entiende se devuelve como cero. El valor anterior, time.Now(),
// convertía un fallo de parseo en "el scrub acabó hace un instante": tres
// pools de producción llevaban nueve días scrubeados y la API decía que había
// terminado hace un minuto.
func TestParseZfsTimeDoesNotInventADate(t *testing.T) {
	for _, in := range []string{
		"",
		"-",
		"dom 13 dic 2026 17:56:43 CET", // un locale que ya no deberíamos ver
		"vete a saber",
	} {
		got := parseZfsTime(in)
		if !got.IsZero() {
			t.Errorf("parseZfsTime(%q) = %s, esperaba el valor cero", in, got)
		}
		if d := time.Since(got); d >= 0 && d < time.Minute {
			t.Errorf("parseZfsTime(%q) devolvió la hora actual", in)
		}
	}
}

// De extremo a extremo con la salida REAL de un pool de citadel-01
// (zpool status -j rpool, recortada): el scrub terminó el 13 de diciembre y
// eso es lo que tiene que decir el contrato, no la hora de la colecta.
func TestParseStatusJSONKeepsTheRealScrubDate(t *testing.T) {
	withTZ(t, "Europe/Madrid") // la zona del host que generó el fichero
	out, err := os.ReadFile("testdata/zpool_status_scrub_finished.json")
	if err != nil {
		t.Fatal(err)
	}
	c := &ZpoolCollector{}
	p := model.Pool{Name: "rpool"}
	if ok := c.parseStatusJSON(out, &p); !ok {
		t.Fatal("parseStatusJSON no reconoció la salida")
	}
	if p.Scrub.State != "done" {
		t.Fatalf("estado del scrub = %q, esperaba \"done\"", p.Scrub.State)
	}
	// end_time del fichero: "Sun Dec 13 12:24:34 AM CET 2026". Las 12 AM son
	// las 00:24 del día 13 en CET, o sea las 23:24 del 12 en UTC. Leído como
	// si fueran 24 horas darían las 12:24, doce horas más tarde.
	want := time.Date(2026, time.December, 12, 23, 24, 34, 0, time.UTC)
	if !p.Scrub.Ts.Equal(want) {
		t.Errorf("fecha del scrub = %s, esperaba %s", p.Scrub.Ts, want)
	}
	// La prueba de que no es time.Now(): la colecta pasa hoy, no el día 13.
	if time.Since(p.Scrub.Ts) < 24*time.Hour {
		t.Errorf("fecha del scrub = %s: eso es la hora de la colecta, no la del scrub", p.Scrub.Ts)
	}
}
