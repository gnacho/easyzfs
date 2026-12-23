// arc_hit_test.go — el hit ratio del ARC tiene que ser el del INTERVALO de
// muestreo, no el cociente de los contadores acumulados desde que se cargó el
// módulo (#336).
//
// MEDIDO en citadel-01 con 5 semanas de uptime:
//
//	acumulado:   hits=12141755624 misses=277543335 ratio=97.77%
//	ultimos 30s: hits=54438       misses=1546     ratio=97.24%
//
// La diferencia entre los dos números NO es el problema; el problema es que el
// acumulado ya no se puede mover: hacen falta 128,3 millones de fallos más para
// bajarlo UN punto, o sea 28,8 días al ritmo de allí, y 19,1 horas aunque el
// ARC fallase en el 100% de los accesos.
package collectors

import (
	"os"
	"path/filepath"
	"testing"

	"easyzfs/internal/model"
)

// arcstatsDe — el fichero tal como lo escribe el kernel, con la cabecera de
// citadel-01 y las filas en su orden real.
func arcstatsDe(hits, misses, size uint64) string {
	return "22 1 0x01 148 40256 13440137548 3042687355748566\n" +
		"name                            type data\n" +
		"hits                            4    " + utoa(hits) + "\n" +
		"misses                          4    " + utoa(misses) + "\n" +
		"demand_data_hits                4    1234\n" +
		"size                            4    " + utoa(size) + "\n" +
		"c_max                           4    16000000000\n"
}

func utoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	return string(b)
}

// lee aplica una lectura al muestreador, como hace readARC en cada pasada.
func lee(t *testing.T, m *muestreadorARC, hits, misses, size uint64) *model.ArcStats {
	t.Helper()
	st, ok := parseArcstats(arcstatsDe(hits, misses, size))
	if !ok {
		t.Fatal("parseArcstats rechazó un fichero válido")
	}
	m.aplicar(st)
	return st
}

// El caso que da nombre a la issue: con los contadores de citadel-01 y un
// intervalo en el que el ARC falla TODO, el panel tiene que decirlo.
func TestElRatioEsDelIntervaloNoDelAcumulado(t *testing.T) {
	var m muestreadorARC
	const h0, m0 = 12141755624, 277543335 // 97,77% acumulado

	lee(t, &m, h0, m0, 8502885856)

	// Siguiente pasada: 2000 accesos, ni un acierto.
	st := lee(t, &m, h0, m0+2000, 8502885856)
	if st.HitSinceBoot {
		t.Error("con dos muestras ya hay tasa del intervalo: no puede seguir marcado como acumulado")
	}
	if st.HitPct != 0 {
		t.Errorf("el ARC falló los 2000 accesos del intervalo y se publica %.2f%%: eso es "+
			"el acumulado de 5 semanas, no lo que está pasando", st.HitPct)
	}
	if st.SizeBytes != 8502885856 {
		t.Errorf("size = %d: es un medidor instantáneo, se publica tal cual", st.SizeBytes)
	}

	// Y al revés: un intervalo perfecto tiene que dar 100, no 97,77.
	st = lee(t, &m, h0+2000, m0+2000, 8502885856)
	if st.HitPct != 100 {
		t.Errorf("intervalo con 2000 aciertos y 0 fallos → %.2f%%, se esperaba 100", st.HitPct)
	}
}

// La primera pasada no tiene contra qué compararse. Se publica el acumulado,
// como la primera línea de arcstat, pero DICIÉNDOLO.
func TestLaPrimeraPasadaSeMarcaComoAcumulado(t *testing.T) {
	var m muestreadorARC
	st := lee(t, &m, 12141755624, 277543335, 1024)
	if !st.HitSinceBoot {
		t.Error("la primera pasada publicó el acumulado sin marcarlo: en la UI se lee igual " +
			"que una tasa actual y no lo es")
	}
	if st.HitPct < 97.7 || st.HitPct > 97.8 {
		t.Errorf("acumulado = %.2f%%, se esperaba 97,77", st.HitPct)
	}
}

// Si se recarga el módulo de ZFS los contadores vuelven a empezar. Restar la
// muestra vieja desbordaría uint64, o sea un número inventado.
func TestUnaRecargaDelModuloNoInventaUnaTasa(t *testing.T) {
	var m muestreadorARC
	lee(t, &m, 12141755624, 277543335, 1024)
	if st := lee(t, &m, 12141755624+900, 277543335+100, 1024); st.HitPct != 90 {
		t.Fatalf("tasa previa = %.2f%%, se esperaba 90", st.HitPct)
	}

	// Módulo recargado: contadores muy por debajo de la muestra guardada.
	st := lee(t, &m, 500, 20, 1024)
	if !st.HitSinceBoot {
		t.Errorf("tras reiniciarse los contadores publicó %.2f%% como tasa del intervalo: "+
			"el delta contra la muestra vieja desborda uint64", st.HitPct)
	}
	if st.HitPct > 100 {
		t.Errorf("tasa imposible: %.2f%%", st.HitPct)
	}

	// Y a partir de ahí vuelve a funcionar con la base nueva.
	if st := lee(t, &m, 1400, 120, 1024); st.HitSinceBoot || st.HitPct != 90 {
		t.Errorf("no se recuperó tras la recarga: %.2f%% (acumulado=%v)", st.HitPct, st.HitSinceBoot)
	}
}

// Un sistema parado no tiene tasa. Publicar 0% se leería como "el ARC no
// acierta nada", que es justo lo contrario de lo que pasa.
func TestSinAccesosEnElIntervaloMantieneLaUltimaTasa(t *testing.T) {
	var m muestreadorARC
	lee(t, &m, 1000, 0, 1024)
	if st := lee(t, &m, 1990, 10, 1024); st.HitPct != 99 {
		t.Fatalf("tasa = %.2f%%, se esperaba 99", st.HitPct)
	}

	st := lee(t, &m, 1990, 10, 1024) // ni un acceso en todo el intervalo
	if st.HitSinceBoot {
		t.Error("un intervalo sin accesos volvió al acumulado")
	}
	if st.HitPct != 99 {
		t.Errorf("un intervalo sin accesos publicó %.2f%%: eso se lee como 'el ARC no acierta "+
			"nada', y lo que pasa es que nadie le ha pedido nada", st.HitPct)
	}
}

// parseArcstats tiene que seguir devolviendo los contadores crudos: sin ellos
// el muestreador no puede restar nada.
func TestParseArcstatsDevuelveLosContadoresCrudos(t *testing.T) {
	st, ok := parseArcstats(arcstatsDe(12142002889, 277547715, 8502885856))
	if !ok {
		t.Fatal("no leyó un arcstats válido")
	}
	if st.Hits != 12142002889 || st.Misses != 277547715 {
		t.Errorf("hits/misses = %d/%d", st.Hits, st.Misses)
	}
	if st.Hits == 1234 {
		t.Error("confundió demand_data_hits con hits")
	}
	if st.SizeBytes != 8502885856 {
		t.Errorf("size = %d", st.SizeBytes)
	}
}

// Y el cableado: el colector tiene que pasar cada lectura por SU muestreador,
// no por uno nuevo en cada pasada (eso dejaría el acumulado para siempre).
func TestElColectorAcumulaEstadoEntrePasadas(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "arcstats")
	escribe := func(hits, misses uint64) {
		if err := os.WriteFile(f, []byte(arcstatsDe(hits, misses, 4096)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	original := arcstatsPath
	arcstatsPath = f
	t.Cleanup(func() { arcstatsPath = original })

	c := NewPerfCollector()
	escribe(12141755624, 277543335)
	if st := c.readARC(t.Context()); st == nil || !st.HitSinceBoot {
		t.Fatal("la primera pasada del colector no publicó el acumulado marcado")
	}
	escribe(12141755624, 277543335+2000) // 2000 fallos, 0 aciertos
	st := c.readARC(t.Context())
	if st == nil {
		t.Fatal("sin ARC en la segunda pasada")
	}
	if st.HitSinceBoot || st.HitPct != 0 {
		t.Errorf("el colector publicó %.2f%% (acumulado=%v): no está guardando la lectura "+
			"anterior entre pasadas", st.HitPct, st.HitSinceBoot)
	}
}

// El respaldo por arc_summary no publica contadores, solo el porcentaje ya
// calculado sobre el acumulado: ahí no hay delta posible y hay que decirlo.
func TestElRespaldoPorArcSummaryEsAcumuladoSiempre(t *testing.T) {
	salida := "ARC size (current):                    25.4 %   3.99 GiB\n" +
		"ARC total hit ratio:                   97.8 %   12.1G\n"
	st, ok := parseArcSummary(salida)
	if !ok {
		t.Fatal("no leyó una salida válida de arc_summary")
	}
	if st.HitPct == 0 {
		t.Fatal("no sacó el porcentaje de aciertos")
	}
	if !st.HitSinceBoot {
		t.Error("el respaldo por arc_summary se publicó como tasa del intervalo: ese camino " +
			"no tiene contadores que restar, solo el porcentaje acumulado que imprime la " +
			"herramienta, así que nunca puede ser una tasa")
	}
}
