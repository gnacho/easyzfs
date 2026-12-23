// vdev_errors_test.go — la alerta de errores NUEVOS por dispositivo (#254).
// ZFS solo degrada un disco cuando sus contadores superan el umbral interno,
// así que por debajo de eso el pool se lee como sano mientras un disco va
// sumando errores, que es justo lo que la app existe para no dejar pasar.
package alerts

import (
	"context"
	"strings"
	"testing"

	"easyzfs/internal/model"
)

func poolConVdevs(name string, vdevs ...model.Vdev) model.Pool {
	// ONLINE y con hueco de sobra: lo único que debe disparar aquí son los
	// contadores, no la capacidad ni el estado.
	return model.Pool{
		Name: name, Status: "ONLINE", Topo: "mirror",
		UsedBytes: 10, TotalBytes: 100, Vdevs: vdevs,
	}
}

func alertasDe(t *testing.T, a *Alerter, kind string) []string {
	t.Helper()
	rows, err := a.db.Query("SELECT message FROM alerts WHERE kind=? ORDER BY source", kind)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var m string
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// El acumulado alto SIN crecimiento no alerta: son errores de un incidente ya
// pasado que nadie ha limpiado con 'zpool clear', y alertar de ellos deja una
// alerta encendida para siempre.
func TestVdevErrores_AcumuladoSinCrecimientoNoAlerta(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()

	a.EvaluatePools(context.Background(), []model.Pool{poolConVdevs("tank",
		model.Vdev{Dev: "sda", Status: "ONLINE", ReadErrors: 4000, CksumErrors: 90000},
	)})
	if msgs := alertasDe(t, a, "vdev_errors"); len(msgs) != 0 {
		t.Errorf("alertas = %d (%q), esperaba 0 sin crecimiento", len(msgs), msgs)
	}
}

func TestVdevErrores_CrecimientoAlertaSoloElDiscoCulpable(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()

	a.EvaluatePools(context.Background(), []model.Pool{poolConVdevs("tank",
		model.Vdev{Dev: "sda", Status: "ONLINE"},
		model.Vdev{Dev: "sdb", Status: "ONLINE", CksumErrors: 12, CksumRecent: 5},
		model.Vdev{Dev: "sdc", Status: "ONLINE"},
	)})
	msgs := alertasDe(t, a, "vdev_errors")
	if len(msgs) != 1 {
		t.Fatalf("alertas = %d (%q), esperaba 1", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "sdb") {
		t.Errorf("la alerta no nombra al disco culpable: %q", msgs[0])
	}
	for _, otro := range []string{"sda", "sdc"} {
		if strings.Contains(msgs[0], otro) {
			t.Errorf("la alerta culpa también a %s: %q", otro, msgs[0])
		}
	}
	if !strings.Contains(msgs[0], "+5") {
		t.Errorf("la alerta no dice cuántos errores son nuevos: %q", msgs[0])
	}
}

// Un dispositivo por alerta: dos discos degradándose a la vez son dos avisos,
// no uno que mencione a los dos ni uno solo que oculte al otro.
func TestVdevErrores_UnaAlertaPorDispositivo(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()

	a.EvaluatePools(context.Background(), []model.Pool{poolConVdevs("tank",
		model.Vdev{Dev: "sda", Status: "ONLINE", ReadRecent: 2},
		model.Vdev{Dev: "sdb", Status: "ONLINE", WriteRecent: 1, CksumRecent: 3},
	)})
	if msgs := alertasDe(t, a, "vdev_errors"); len(msgs) != 2 {
		t.Fatalf("alertas = %d (%q), esperaba 2", len(msgs), msgs)
	}
}

// Los tres contadores cuentan por separado: un disco que solo pierde
// escrituras no puede pasar desapercibido porque sus otros dos estén a cero.
func TestVdevErrores_CadaContadorDispara(t *testing.T) {
	for _, caso := range []struct {
		nombre string
		v      model.Vdev
	}{
		{"lectura", model.Vdev{Dev: "sda", Status: "ONLINE", ReadRecent: 1}},
		{"escritura", model.Vdev{Dev: "sda", Status: "ONLINE", WriteRecent: 1}},
		{"checksum", model.Vdev{Dev: "sda", Status: "ONLINE", CksumRecent: 1}},
	} {
		t.Run(caso.nombre, func(t *testing.T) {
			a, closeDB := newTestAlerter(t)
			defer closeDB()
			a.EvaluatePools(context.Background(), []model.Pool{poolConVdevs("tank", caso.v)})
			if msgs := alertasDe(t, a, "vdev_errors"); len(msgs) != 1 {
				t.Errorf("alertas = %d (%q), esperaba 1 por %s", len(msgs), msgs, caso.nombre)
			}
		})
	}
}

// Mismo disco, varias pasadas: una sola alerta activa que refresca su
// mensaje, no una nueva cada diez minutos (el bug de spam de #250/3-Ago-2026).
func TestVdevErrores_NoHaceSpamEnPasadasSucesivas(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	ctx := context.Background()

	a.EvaluatePools(ctx, []model.Pool{poolConVdevs("tank",
		model.Vdev{Dev: "sda", Status: "ONLINE", CksumErrors: 5, CksumRecent: 5})})
	a.EvaluatePools(ctx, []model.Pool{poolConVdevs("tank",
		model.Vdev{Dev: "sda", Status: "ONLINE", CksumErrors: 9, CksumRecent: 4})})

	msgs := alertasDe(t, a, "vdev_errors")
	if len(msgs) != 1 {
		t.Fatalf("alertas = %d (%q), esperaba 1 (dedupe por source+kind)", len(msgs), msgs)
	}
	if !strings.Contains(msgs[0], "+4") {
		t.Errorf("mensaje no refrescado al último crecimiento: %q", msgs[0])
	}
}

// Dos pools con un 'sda' cada uno son dos dispositivos distintos: la clave de
// la alerta lleva el pool, o el segundo se dedupe contra el primero y se
// pierde.
func TestVdevErrores_MismoNombreEnDosPools(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()

	a.EvaluatePools(context.Background(), []model.Pool{
		poolConVdevs("tank", model.Vdev{Dev: "sda", Status: "ONLINE", ReadRecent: 1}),
		poolConVdevs("backup", model.Vdev{Dev: "sda", Status: "ONLINE", ReadRecent: 1}),
	})
	if msgs := alertasDe(t, a, "vdev_errors"); len(msgs) != 2 {
		t.Fatalf("alertas = %d (%q), esperaba 2 (una por pool)", len(msgs), msgs)
	}
}
