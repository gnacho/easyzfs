package series

import (
	"context"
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
func TestRangeRFC3339Window(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "t.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	// 73 muestras horarias (3 días) en el formato que escriben los colectores.
	now := time.Now().UTC().Truncate(time.Hour)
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
	if got[0].Ts != from.Unix() {
		t.Errorf("primer punto %s, want %s",
			time.Unix(got[0].Ts, 0).UTC().Format(time.RFC3339), from.Format(time.RFC3339))
	}
	// Lo que de verdad rompía: el día en curso no aparecía nunca.
	newest := got[len(got)-1].Ts
	if want := to.Add(-time.Hour).Unix(); newest != want {
		t.Errorf("punto mas reciente %s, want %s",
			time.Unix(newest, 0).UTC().Format(time.RFC3339),
			time.Unix(want, 0).UTC().Format(time.RFC3339))
	}
	today := 0
	for _, p := range got {
		if time.Unix(p.Ts, 0).UTC().Format("2006-01-02") == now.Format("2006-01-02") {
			today++
		}
	}
	if today == 0 {
		t.Error("ninguna muestra del dia en curso en el rango")
	}
}
