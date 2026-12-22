// zfstime_test.go — las fechas de zpool status se leen o se declaran
// desconocidas, pero no se inventan (#252). Las cadenas de aquí están copiadas
// de citadel-01 (zfs-2.4.4-pve1), no escritas a mano.
package collectors

import (
	"os"
	"testing"
	"time"

	"easyzfs/internal/model"
)

func TestParseZfsTimeReadsWhatZpoolEmits(t *testing.T) {
	// Mismo instante en los tres formatos que produce zpool 2.4.
	cases := map[string]string{
		"texto (ctime, sin zona)":     "Sun Dec 13 17:56:43 2026",
		"JSON con LC_ALL=C":           "Sun Dec 13 17:56:43 CET 2026",
		"JSON con locale de 12 horas": "Sun Dec 13 05:56:43 PM CET 2026",
	}
	for name, in := range cases {
		got := parseZfsTime(in)
		if got.IsZero() {
			t.Errorf("%s: no se parseó %q", name, in)
			continue
		}
		if y, m, d := got.Date(); y != 2026 || m != time.December || d != 13 {
			t.Errorf("%s: %q -> %s, esperaba el 13 de diciembre de 2026", name, in, got)
		}
		// La hora se compara en la zona de origen: CET es +1, y el caso sin
		// zona se interpreta como UTC, así que ambos dan 17:56 ahí.
		if got.Hour() != 16 && got.Hour() != 17 {
			t.Errorf("%s: %q -> hora %d, esperaba 16 (CET→UTC) o 17 (sin zona)", name, in, got.Hour())
		}
	}
}

// Las 12 horas importan de verdad: a las 5 de la tarde, "05:56:43 PM" leído
// como 24 horas daría las 5 de la MAÑANA, doce horas antes.
func TestParseZfsTimeHandlesAfternoon(t *testing.T) {
	got := parseZfsTime("Sun Dec 13 05:56:43 PM CET 2026")
	if got.IsZero() {
		t.Fatal("no se parseó la variante de 12 horas")
	}
	if got.UTC().Hour() != 16 {
		t.Errorf("hora UTC = %d, esperaba 16 (17:56 CET)", got.UTC().Hour())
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
