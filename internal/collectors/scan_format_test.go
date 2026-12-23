// scan_format_test.go — la línea de progreso de un scan cambió de forma en
// OpenZFS 2.2, y 'zpool status --json' no existe hasta 2.3, así que el parseo
// de texto es la única vía en 2.0, 2.1 y 2.2. Estos tests fijan que las dos
// formas dan las MISMAS dos cantidades (examinado y total) y que un scrub en
// pausa no desaparece de la vista (issue #276).
//
// Las cadenas salen literalmente de cmd/zpool/zpool_main.c:
//
//	2.0/2.1:  "\t%s scanned at %s/s, %s issued at %s/s, %s total\n"
//	2.2+:     "\t%s / %s scanned" " at %s/s" ", %s / %s issued" " at %s/s" "\n"
package collectors

import (
	"testing"

	"easyzfs/internal/model"
)

const cuerpoConfig = `config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0
	  raidz1-0  ONLINE       0     0     0
	    sdb     ONLINE       0     0     0
	    sdc     ONLINE       0     0     0

errors: No known data errors
`

// Mismo scrub (3.61 TiB examinados de 16 TiB) tal y como lo cuenta cada
// versión. La app tiene que publicar lo mismo en los tres casos.
const (
	scan21 = `  pool: tank
 state: ONLINE
  scan: scrub in progress since Tue Aug 12 02:00:00 2025
	3.61T scanned at 150M/s, 8.02T issued at 200M/s, 16.0T total
	0B repaired, 45.01% done, 04:12:33 to go
` + cuerpoConfig

	scan22 = `  pool: tank
 state: ONLINE
  scan: scrub in progress since Tue Aug 12 02:00:00 2025
	3.61T / 16.0T scanned at 150M/s, 8.02T / 15.9T issued at 200M/s
	0B repaired, 45.01% done, 04:12:33 to go
` + cuerpoConfig

	// En pausa desaparecen los "at %s/s" (el 'if (pause == 0)' de zpool) y
	// también el ", %s to go".
	scan22Pausa = `  pool: tank
 state: ONLINE
  scan: scrub paused since Tue Aug 12 02:00:00 2025
	3.61T / 16.0T scanned, 8.02T / 15.9T issued
	0B repaired, 45.01% done
` + cuerpoConfig
)

func TestScanBytesIgualEnTodosLosFormatos(t *testing.T) {
	for _, caso := range []struct{ nombre, out string }{
		{"2.0/2.1", scan21},
		{"2.2+", scan22},
		{"2.2 en pausa", scan22Pausa},
	} {
		t.Run(caso.nombre, func(t *testing.T) {
			p := &model.Pool{Name: "tank"}
			(&ZpoolCollector{}).parseStatusText(caso.out, p)
			// Lo examinado, no lo emitido ni el total. Leer la cifra
			// pegada a la palabra "scanned" da 16.0T en el formato
			// nuevo, y entonces la tarjeta dice haber escaneado más
			// bytes de los que tiene el pool.
			if got := gb(p.Scrub.BytesDone); got != "3.61T" {
				t.Errorf("bytes_done = %s, esperaba 3.61T", got)
			}
			if got := gb(p.Scrub.BytesTotal); got != "16.00T" {
				t.Errorf("bytes_total = %s, esperaba 16.00T", got)
			}
			// La barra que pinta PoolCard.tsx no puede pasar del 100%.
			if p.Scrub.BytesDone > p.Scrub.BytesTotal {
				t.Errorf("done %d > total %d: la barra se saldría",
					p.Scrub.BytesDone, p.Scrub.BytesTotal)
			}
			if p.Scrub.Pct < 45.0 || p.Scrub.Pct > 45.1 {
				t.Errorf("pct = %v, esperaba ~45.01", p.Scrub.Pct)
			}
		})
	}
}

// Un scrub en pausa es un scrub a medias, y la propia app sabe pausarlo
// (POST /api/pools/{name}/scrub {"action":"pause"}). Antes ninguna rama de
// parseScanLine casaba con "scrub paused since", el estado se quedaba vacío y
// el scan desaparecía: sin porcentaje, sin bytes y con el botón ofreciendo
// empezar un scrub que ya estaba al 45%.
func TestScanPausadoSigueVisible(t *testing.T) {
	p := &model.Pool{Name: "tank"}
	(&ZpoolCollector{}).parseStatusText(scan22Pausa, p)
	if p.Scrub.State != "running" {
		t.Errorf("state = %q, esperaba running (en pausa, pero en curso)", p.Scrub.State)
	}
	if p.Scrub.Kind != "scrub" {
		t.Errorf("kind = %q, esperaba scrub", p.Scrub.Kind)
	}
	if p.Scrub.Pct == 0 {
		t.Error("pct = 0: el scan pausado se pierde entero")
	}
	// Sin tasa de avance no hay estimación, y zpool no la imprime.
	if p.Scrub.EtaSec != 0 {
		t.Errorf("eta = %d, esperaba 0 (en pausa zpool no da estimación)", p.Scrub.EtaSec)
	}
}

// La expansión de un raidz (2.3+) imprime "%s / %s copied", con el mismo
// problema que "scanned": la cifra pegada a la palabra es el total.
func TestExpansionLeeCopiadoYTotal(t *testing.T) {
	out := `  pool: tank
 state: ONLINE
  scan: raidz expansion in progress since Tue Aug 12 02:00:00 2025
	2.40T / 5.26T copied at 180M/s, 45.67% done, 01:12:33 to go
` + cuerpoConfig
	p := &model.Pool{Name: "tank"}
	(&ZpoolCollector{}).parseStatusText(out, p)
	if p.Scrub.Kind != "expand" || p.Scrub.State != "running" {
		t.Fatalf("kind=%q state=%q, esperaba expand/running", p.Scrub.Kind, p.Scrub.State)
	}
	if gb(p.Scrub.BytesDone) != "2.40T" || gb(p.Scrub.BytesTotal) != "5.26T" {
		t.Errorf("bytes done=%s total=%s, esperaba 2.40T/5.26T",
			gb(p.Scrub.BytesDone), gb(p.Scrub.BytesTotal))
	}
}

// El removal de un dispositivo usa una tercera forma, "%s copied out of %s",
// que es la única donde el total va detrás de la palabra.
func TestRemovalLeeCopiadoYTotal(t *testing.T) {
	line := "	2.40T copied out of 5.26T at 180M/s, 45.67% done, 01:12:33 to go"
	done, total := copiedBytes(line)
	if gb(done) != "2.40T" || gb(total) != "5.26T" {
		t.Errorf("done=%s total=%s, esperaba 2.40T/5.26T", gb(done), gb(total))
	}
}

// Una línea sin cifras no debe borrar lo ya leído de la línea anterior.
func TestScanBytesNoPisaConLineaSinCifras(t *testing.T) {
	for _, l := range []string{
		"	0B repaired, 45.01% done, 04:12:33 to go",
		"	114G resilvered, 12.30% done",
		"errors: No known data errors",
	} {
		if d, tt := scanBytes(l); d != 0 || tt != 0 {
			t.Errorf("scanBytes(%q) = %d/%d, esperaba 0/0", l, d, tt)
		}
		if d, tt := copiedBytes(l); d != 0 || tt != 0 {
			t.Errorf("copiedBytes(%q) = %d/%d, esperaba 0/0", l, d, tt)
		}
	}
}
