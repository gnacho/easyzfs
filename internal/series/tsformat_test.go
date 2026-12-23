package series

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"easyzfs/internal/db"
)

// TestRangeRFC3339Window — ts se guarda en RFC3339 ("…T…Z") mientras que
// datetime() devuelve "… …" con espacio: el byte 11 ('T' 0x54 frente a ' '
// 0x20) decidía cualquier comparación dentro del mismo día natural y la ventana
// se desplazaba un día entero, de modo que el rango devolvía el día anterior
// completo y ni una sola muestra del día en curso (#217).
//
// La ventana NO se ancla en time.Now(): el CI corre en UTC y cruza medianoche
// seis horas antes que Madrid, y una ventana [now-24h, now) lanzada a las 00:30
// UTC termina en la 01:00 de hoy, con su muestra más nueva a las 00:00, así que
// cualquier aserción sobre "el día en curso" era roja una hora de cada
// veinticuatro (#268). Se prueba a varias horas del día, la medianoche
// incluida, fijando el instante en vez de heredar el del runner.
func TestRangeRFC3339Window(t *testing.T) {
	midnight := time.Now().UTC().Truncate(24 * time.Hour)
	for _, hour := range []int{0, 1, 12, 23} {
		anchor := midnight.Add(time.Duration(hour) * time.Hour)
		t.Run(fmt.Sprintf("corte_a_las_%02dZ", hour), func(t *testing.T) {
			rangeWindowCase(t, anchor)
		})
	}
}

// rangeWindowCase — la ventana de 24 h que termina en 'now', con 73 muestras
// horarias (3 días) escritas en el formato de los colectores.
func rangeWindowCase(t *testing.T, now time.Time) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "t.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	for h := 72; h >= 0; h-- {
		ts := now.Add(-time.Duration(h) * time.Hour)
		if _, err := d.Exec("INSERT INTO series(source, ts, value) VALUES (?,?,?)",
			"disk.sda.temp", ts.Format(time.RFC3339), float64(40+h)); err != nil {
			t.Fatal(err)
		}
	}
	from, to := now.Add(-24*time.Hour), now
	got, err := Range(context.Background(), d, "disk.sda.temp",
		from.Unix(), to.Unix(), 10000, 30)
	if err != nil {
		t.Fatal(err)
	}
	// Ventana semiabierta [from, to): las 24 muestras de from a to-1h.
	if len(got) != 24 {
		t.Fatalf("ventana de 24h: got %d puntos, want 24", len(got))
	}
	for _, p := range got {
		if p.Ts < from.Unix() || p.Ts >= to.Unix() {
			t.Errorf("punto fuera de [from, to): %s",
				time.Unix(p.Ts, 0).UTC().Format(time.RFC3339))
			break
		}
	}
	// Si la ventana se desplazara un día entero, el primero no sería 'from'.
	if got[0].Ts != from.Unix() {
		t.Errorf("primer punto %s, want %s",
			time.Unix(got[0].Ts, 0).UTC().Format(time.RFC3339), from.Format(time.RFC3339))
	}
	newest := got[len(got)-1].Ts
	if want := to.Add(-time.Hour).Unix(); newest != want {
		t.Errorf("punto mas reciente %s, want %s",
			time.Unix(newest, 0).UTC().Format(time.RFC3339),
			time.Unix(want, 0).UTC().Format(time.RFC3339))
	}
	// Lo que de verdad rompía #217: la comparación de cadenas dentro del
	// MISMO día natural que el corte. Cuando 'to' cae a media mañana, las
	// muestras de ese mismo día anteriores al corte tienen que estar; con el
	// corte en punto de medianoche no hay ninguna que comparar, y entonces
	// el extremo que ejerce esa comparación es 'from'.
	sameDayAs := func(ref time.Time) int {
		n := 0
		for _, p := range got {
			if time.Unix(p.Ts, 0).UTC().Format("2006-01-02") == ref.Format("2006-01-02") {
				n++
			}
		}
		return n
	}
	if to.Hour() > 0 {
		if n := sameDayAs(to); n != to.Hour() {
			t.Errorf("muestras del día del corte (%s): %d, want %d",
				to.Format("2006-01-02"), n, to.Hour())
		}
	}
	if n := sameDayAs(from); n == 0 {
		t.Errorf("ninguna muestra del día de 'from' (%s) en el rango", from.Format("2006-01-02"))
	}
}
