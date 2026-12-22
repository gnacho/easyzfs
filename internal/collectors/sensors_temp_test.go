// sensors_temp_test.go — Temp no puede devolver la temperatura de OTRO disco
// (#248). La lectura de hwmon pisa a la de smartctl a propósito (se refresca
// cada 30 s contra 10 min) y es la que alimenta la alerta disk_temp, así que
// equivocarse de disco aquí apaga un aviso real o inventa uno falso.
package collectors

import "testing"

func newTemps(t *testing.T, m map[string]float64) *SensorsCollector {
	t.Helper()
	return &SensorsCollector{temps: m}
}

// Pasado sdz el kernel numera sdaa, sdab… Un JBOD de más de 26 discos, que es
// el hardware típico de esta aplicación, los tiene.
func TestTempDoesNotLeakAcrossDisksPastSdz(t *testing.T) {
	c := newTemps(t, map[string]float64{"sda": 31, "sdb": 32})

	for _, dev := range []string{"sdaa", "sdab", "sdaz", "sdba"} {
		if got, ok := c.Temp(dev); ok {
			t.Errorf("Temp(%q) = %.1f (de otro disco), esperaba sin dato", dev, got)
		}
	}
}

// Y tampoco al revés: un sensor de 'sdaa' no puede responder por 'sda'.
func TestTempDoesNotAnswerForAShorterName(t *testing.T) {
	c := newTemps(t, map[string]float64{"sdaa": 44})

	if got, ok := c.Temp("sda"); ok {
		t.Errorf("Temp(\"sda\") = %.1f (es la de sdaa), esperaba sin dato", got)
	}
}

// El caso que justificaba la coincidencia laxa sigue cubierto, por si alguna
// vez llega el nombre de una partición.
func TestTempFallsBackToTheWholeDisk(t *testing.T) {
	c := newTemps(t, map[string]float64{"sdb": 32, "nvme0n1": 40})

	cases := map[string]float64{
		"sdb":       32,
		"sdb1":      32,
		"sdb12":     32,
		"nvme0n1":   40,
		"nvme0n1p1": 40,
	}
	for dev, want := range cases {
		got, ok := c.Temp(dev)
		if !ok || got != want {
			t.Errorf("Temp(%q) = %.1f, ok=%v; esperaba %.1f", dev, got, ok, want)
		}
	}
}

// Un disco sin sensor devuelve "no hay dato", que es lo que deja en pie la
// lectura de smartctl en vez de sustituirla por una ajena.
func TestTempReportsNoDataForAnUnknownDisk(t *testing.T) {
	c := newTemps(t, map[string]float64{"sda": 31})

	if got, ok := c.Temp("sdc"); ok || got != 0 {
		t.Errorf("Temp(\"sdc\") = %.1f, ok=%v; esperaba 0/false", got, ok)
	}
	if got, ok := c.Temp(""); ok {
		t.Errorf("Temp(\"\") = %.1f, ok=%v; esperaba 0/false", got, ok)
	}
}
