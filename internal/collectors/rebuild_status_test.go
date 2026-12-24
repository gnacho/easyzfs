package collectors

import (
	"os"
	"testing"

	"easyzfs/internal/model"
)

// Muestras reales de OpenZFS 2.4.4 (Proxmox): espejo sobre ficheros con
// 'zpool attach -s' (rebuild secuencial), capturadas en marcha y al terminar,
// cuando ZFS ya había lanzado el scrub automático de después (#462).

func leeMuestra(t *testing.T, f string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func compruebaRebuildEnMarcha(t *testing.T, s model.ScrubInfo) {
	t.Helper()
	if s.State != "running" || s.Kind != "resilver" {
		t.Fatalf("rebuild en marcha leído como %+v", s)
	}
	if s.Pct < 99.9 || s.BytesTotal < 2<<30 {
		t.Fatalf("progreso mal leído: %+v", s)
	}
}

func compruebaScrubTrasRebuild(t *testing.T, s model.ScrubInfo) {
	t.Helper()
	// zpool imprime la hora local del host, sin zona en el texto.
	want := parseZfsTime("Thu Dec 24 05:23:12 2026")
	if s.State != "done" || s.Kind != "scrub" || !s.Ts.Equal(want) {
		t.Fatalf("esperaba el scrub de %v (posterior al rebuild), leído %+v", want, s)
	}
}

func TestRebuildSecuencialEnMarchaJSON(t *testing.T) {
	p := model.Pool{Name: "ez462test"}
	if !(&ZpoolCollector{}).parseStatusJSON(leeMuestra(t, "zpool_status_rebuild_active.json"), &p) {
		t.Fatal("parseStatusJSON no reconoció la salida")
	}
	compruebaRebuildEnMarcha(t, p.Scrub)
}

func TestRebuildSecuencialEnMarchaTexto(t *testing.T) {
	p := model.Pool{Name: "ez462test"}
	(&ZpoolCollector{}).parseStatusText(string(leeMuestra(t, "zpool_status_rebuild_active.txt")), &p)
	compruebaRebuildEnMarcha(t, p.Scrub)
}

func TestTrasElRebuildSeMuestraElScrubMasRecienteJSON(t *testing.T) {
	p := model.Pool{Name: "ez462test"}
	if !(&ZpoolCollector{}).parseStatusJSON(leeMuestra(t, "zpool_status_rebuild_then_scrub.json"), &p) {
		t.Fatal("parseStatusJSON no reconoció la salida")
	}
	compruebaScrubTrasRebuild(t, p.Scrub)
}

func TestTrasElRebuildSeMuestraElScrubMasRecienteTexto(t *testing.T) {
	p := model.Pool{Name: "ez462test"}
	(&ZpoolCollector{}).parseStatusText(string(leeMuestra(t, "zpool_status_rebuild_then_scrub.txt")), &p)
	compruebaScrubTrasRebuild(t, p.Scrub)
}

// Con un scrub en marcha y un rebuild terminado después, las líneas de
// progreso del scrub no se pierden y el rebuild terminado no lo tapa.
func TestScanEnMarchaGanaAUnoTerminado(t *testing.T) {
	out := `  pool: tank
 state: ONLINE
  scan: scrub in progress since Thu Dec 24 05:30:00 2026
	1.00G / 4.00G scanned at 100M/s, 1.00G / 4.00G issued at 100M/s
	0B repaired, 25.00% done, 00:00:30 to go
  scan: resilvered (mirror-0) 2.44G in 00:00:11 with 0 errors on Thu Dec 24 05:23:06 2026
config:
`
	p := model.Pool{Name: "tank"}
	(&ZpoolCollector{}).parseStatusText(out, &p)
	if p.Scrub.State != "running" || p.Scrub.Kind != "scrub" || p.Scrub.Pct != 25 || p.Scrub.EtaSec != 30 {
		t.Fatalf("leído %+v", p.Scrub)
	}
}
