// progress_test.go — progreso de scans (scrub/resilver/trim): JSON y texto.
package collectors

import (
	"fmt"
	"testing"
	"time"

	"easyzfs/internal/model"
)

// Salida de 'zpool status' con scrub al 45%, formato de OpenZFS 2.0/2.1:
// "\t%s scanned at %s/s, %s issued at %s/s, %s total\n" (zpool_main.c). Las
// tres cifras son examinado, emitido y total, en ese orden.
const statusScrub45 = `  pool: tank
 state: ONLINE
  scan: scrub in progress since Tue Aug 12 02:00:00 2025
	3.61T scanned at 150M/s, 8.02T issued at 200M/s, 16.0T total
	0B repaired, 45.01% done, 04:12:33 to go
config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0
	  raidz1-0  ONLINE       0     0     0
	    sdb1    ONLINE       0     0     0
	    sdc1    ONLINE       0     0     0
	    sdd1    ONLINE       0     0     0

errors: No known data errors
`

// Resilver al 12%, formato de OpenZFS 2.2+:
//
//	"\t%s / %s scanned"  " at %s/s"  ", %s / %s issued"  " at %s/s"  "\n"
//	"\t%s resilvered, %.2f%% done"  ", %s to go\n"
//
// Las dos cifras de bytes van SIEMPRE en la misma línea: el '\n' de
// print_scan_scrub_resilver_status va detrás de 'issued'. Este fixture las
// tenía en tres líneas sueltas, una forma que ningún zpool imprime (#276).
const statusResilver12 = `  pool: ssd
 state: DEGRADED
  scan: resilver in progress since Tue Aug 12 10:00:00 2025
	120G / 1.00T scanned at 1.2G/s, 115G / 1000G issued at 1.1G/s
	114G resilvered, 12.30% done, 00:25:10 to go
config:

	NAME          STATE     READ WRITE CKSUM
	ssd           DEGRADED     0     0     0
	  mirror-0    DEGRADED     0     0     0
	    nvme0n1   ONLINE       0     0     0
	    replacing-1 DEGRADED   0     0     0
	      old     UNAVAIL      0     0     0
	      nvme1n1 ONLINE       0     0     0

errors: No known data errors
`

// 'zpool status -t' con trim en curso. El estado del trim va en la COLUMNA
// DEL VDEV HOJA, no en la línea 'scan:': lo imprime print_status_trim() de
// cmd/zpool/zpool_main.c como "  (%d%% trimmed%s)". No hay columna TRIM, ni
// recuento de bytes, ni estimación. Los dos discos van por distinto sitio a
// propósito: el pool no ha terminado hasta que termina el último (#278).
const statusTrimRunning = `  pool: ssd
 state: ONLINE
  scan: scrub repaired 0B in 00:12:03 with 0 errors on Sun Dec 13 00:24:34 2026
config:

	NAME          STATE     READ WRITE CKSUM
	ssd           ONLINE       0     0     0
	  mirror-0    ONLINE       0     0     0
	    nvme0n1   ONLINE       0     0     0  (45% trimmed, started at Tue Aug 12 03:00:00 2025)
	    nvme1n1   ONLINE       0     0     0  (61% trimmed, started at Tue Aug 12 03:00:00 2025)

errors: No known data errors
`

// Trim en pausa: 'zpool trim -s' lo suspende y zpool intercala ", suspended"
// antes del "started at". Cuenta como en curso, igual que un scrub en pausa
// (#276): un trim a medias que desaparece de la vista es peor que uno parado.
const statusTrimSuspended = `  pool: ssd
 state: ONLINE
  scan: scrub repaired 0B in 00:12:03 with 0 errors on Sun Dec 13 00:24:34 2026
config:

	NAME          STATE     READ WRITE CKSUM
	ssd           ONLINE       0     0     0
	    nvme0n1   ONLINE       0     0     0  (45% trimmed, suspended, started at Tue Aug 12 03:00:00 2025)

errors: No known data errors
`

// Trim terminado. Salida REAL de producción (zfs-2.4.4-pve1, 'zpool status -t
// rpool'): el estado COMPLETE se queda pegado en la columna del vdev para
// siempre, así que publicarlo taparía el scrub de la línea 'scan:'.
const statusTrimDone = `  pool: rpool
 state: ONLINE
  scan: scrub repaired 0B in 00:00:31 with 0 errors on Sun Dec 13 00:24:34 2026
config:

	NAME                               STATE     READ WRITE CKSUM
	rpool                              ONLINE       0     0     0
	  nvme-eui.0025385691b18648-part3  ONLINE       0     0     0  (100% trimmed, completed at Sun Jul  5 00:24:56 2026)

errors: No known data errors
`

// Discos giratorios: no soportan trim. Salida real del pool de datos de la
// misma máquina.
const statusTrimUnsupported = `  pool: TheZBox
 state: ONLINE
  scan: scrub repaired 0B in 08:21:05 with 0 errors on Sun Dec 13 08:45:12 2026
config:

	NAME                              STATE     READ WRITE CKSUM
	TheZBox                           ONLINE       0     0     0
	  raidz1-0                        ONLINE       0     0     0
	    ata-ST12000NM0127_ZJV28A7R    ONLINE       0     0     0  (trim unsupported)
	    wwn-0x5000c500b543f1f8-part1  ONLINE       0     0     0  (trim unsupported)

errors: No known data errors
`

func TestParseStatusTextScrub45(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank", Vdevs: []model.Vdev{}}
	c.parseStatusText(statusScrub45, p)
	s := p.Scrub
	if s.State != "running" || s.Kind != "scrub" {
		t.Fatalf("state=%q kind=%q, esperaba running/scrub", s.State, s.Kind)
	}
	if s.Pct < 44.9 || s.Pct > 45.1 {
		t.Errorf("pct=%v, esperaba ~45", s.Pct)
	}
	if s.EtaSec != 4*3600+12*60+33 {
		t.Errorf("eta=%d, esperaba %d", s.EtaSec, 4*3600+12*60+33)
	}
	// Examinado y total, las mismas dos cantidades que publica la vía JSON
	// (examined/to_examine). El 8.02T de 'issued' que va en medio es otra
	// cosa y no puede acabar de total (#276).
	if gb(s.BytesDone) != "3.61T" || gb(s.BytesTotal) != "16.00T" {
		t.Errorf("bytes done=%s total=%s, esperaba 3.61T/16.00T", gb(s.BytesDone), gb(s.BytesTotal))
	}
}

// gb — tamaño en TiB con dos decimales, para comparar sin depender del
// formateador de la app.
func gb(n uint64) string {
	return fmt.Sprintf("%.2fT", float64(n)/(1<<40))
}

func TestParseStatusTextResilver12(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "ssd", Vdevs: []model.Vdev{}}
	c.parseStatusText(statusResilver12, p)
	s := p.Scrub
	if s.State != "running" || s.Kind != "resilver" {
		t.Fatalf("state=%q kind=%q, esperaba running/resilver", s.State, s.Kind)
	}
	if s.Pct < 12.2 || s.Pct > 12.4 {
		t.Errorf("pct=%v, esperaba ~12.3", s.Pct)
	}
	if s.EtaSec != 25*60+10 {
		t.Errorf("eta=%d, esperaba %d", s.EtaSec, 25*60+10)
	}
	if gb(s.BytesDone) != "0.12T" || gb(s.BytesTotal) != "1.00T" {
		t.Errorf("bytes done=%s total=%s, esperaba 0.12T/1.00T", gb(s.BytesDone), gb(s.BytesTotal))
	}
}

// El porcentaje del pool es el MÍNIMO de las hojas que siguen trimando: con
// 45% y 61% el pool va por 45, porque no acaba hasta que acaba la más lenta.
func TestTrimFromStatusRunning(t *testing.T) {
	s, ok := trimFromStatus(statusTrimRunning)
	if !ok {
		t.Fatal("ok=false, esperaba un trim en curso")
	}
	if s.State != "running" || s.Kind != "trim" {
		t.Fatalf("state=%q kind=%q, esperaba running/trim", s.State, s.Kind)
	}
	if s.Pct != 45 {
		t.Errorf("pct=%v, esperaba 45 (el mínimo de 45 y 61)", s.Pct)
	}
	// Esta salida no trae ni bytes ni ETA: cero es honesto, inventarlos no.
	if s.BytesDone != 0 || s.BytesTotal != 0 || s.EtaSec != 0 {
		t.Errorf("bytes=%d/%d eta=%d, esperaba 0: zpool no los da en esta salida",
			s.BytesDone, s.BytesTotal, s.EtaSec)
	}
}

func TestTrimFromStatusSuspended(t *testing.T) {
	s, ok := trimFromStatus(statusTrimSuspended)
	if !ok {
		t.Fatal("ok=false: un trim suspendido sigue siendo un trim a medias")
	}
	if s.State != "running" || s.Kind != "trim" || s.Pct != 45 {
		t.Errorf("state=%q kind=%q pct=%v, esperaba running/trim/45", s.State, s.Kind, s.Pct)
	}
}

// Un trim COMPLETADO no se publica: el '(100% trimmed, completed at Jul 5)'
// se queda en la columna del vdev para siempre y ocuparía el hueco de
// ScrubInfo, tapando el scrub de diciembre que sí dice la línea 'scan:'.
func TestTrimFromStatusDoneNoSePublica(t *testing.T) {
	if _, ok := trimFromStatus(statusTrimDone); ok {
		t.Error("ok=true para un trim terminado: taparía el último scrub")
	}
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "rpool", Scrub: model.ScrubInfo{
		State: "done", Kind: "scrub", Ts: time.Date(2026, 12, 13, 0, 24, 34, 0, time.UTC)}}
	c.parseTrimStatus(statusTrimDone, p)
	if p.Scrub.Kind != "scrub" || p.Scrub.Ts.Format("2006-01-02") != "2026-12-13" {
		t.Errorf("kind=%q ts=%q: el trim de julio pisó el scrub de diciembre",
			p.Scrub.Kind, p.Scrub.Ts.Format("2006-01-02"))
	}
}

// Discos que no soportan trim, y un pool sin nada de trim en la salida.
func TestTrimFromStatusSinTrimActivo(t *testing.T) {
	for nombre, out := range map[string]string{
		"unsupported": statusTrimUnsupported,
		"scrub":       statusScrub45,
		"vacio":       "",
	} {
		if s, ok := trimFromStatus(out); ok {
			t.Errorf("%s: ok=true (pct=%v), esperaba ningún trim en curso", nombre, s.Pct)
		}
	}
}

// Un scrub/resilver en curso no se pisa con el trim simultáneo: los dos pueden
// correr a la vez y en la representación unificada manda el scan de datos.
func TestParseTrimNoPisaScrub(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "ssd", Scrub: model.ScrubInfo{State: "running", Kind: "scrub", Pct: 30}}
	c.parseTrimStatus(statusTrimRunning, p)
	if p.Scrub.Kind != "scrub" || p.Scrub.Pct != 30 {
		t.Errorf("kind=%q pct=%v: el trim pisó el scrub en curso", p.Scrub.Kind, p.Scrub.Pct)
	}
}

// Y al revés: sin scan de datos en curso, el trim sí ocupa el hueco.
func TestParseTrimRellenaSinScrub(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "ssd", Scrub: model.ScrubInfo{State: "done", Kind: "scrub", Pct: 100}}
	c.parseTrimStatus(statusTrimRunning, p)
	if p.Scrub.Kind != "trim" || p.Scrub.State != "running" || p.Scrub.Pct != 45 {
		t.Errorf("kind=%q state=%q pct=%v, esperaba trim/running/45",
			p.Scrub.Kind, p.Scrub.State, p.Scrub.Pct)
	}
}

// JSON con scan_stats rellena bytes (examined/to_examine).
func TestParseStatusJSONScanBytes(t *testing.T) {
	out := []byte(`{"pools":{"tank":{"name":"tank","state":"ONLINE","vdevs":{},
		"scan_stats":{"function":"SCRUB","state":"DSS_SCANNING","percentage":45.0,
			"to_examine":"8.02T","examined":"3.61T","pass_start":1754964000,
			"total_secs_left":"15153","errors":"0"}}}}`)
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if !c.parseStatusJSON(out, p) {
		t.Fatal("parseStatusJSON devolvió false")
	}
	s := p.Scrub
	if s.State != "running" || s.Pct != 45 {
		t.Fatalf("state=%q pct=%v", s.State, s.Pct)
	}
	if s.BytesDone == 0 || s.BytesTotal == 0 || s.BytesDone >= s.BytesTotal {
		t.Errorf("bytes done=%d total=%d", s.BytesDone, s.BytesTotal)
	}
	if s.EtaSec != 15153 {
		t.Errorf("eta=%d, esperaba 15153", s.EtaSec)
	}
}

// Salida de 'zpool status' con RAID-Z expansion en curso (OpenZFS 2.3):
// "\t%s / %s copied at %s/s, %.2f%% done" (print_raidz_expand_status). Antes
// este fixture decía "2.40T copied at 180M/s", una forma que ninguna versión
// imprime, y por eso no cazaba que el parser se quedaba con el total (#276).
const statusExpandRunning = `  pool: tank
 state: ONLINE
  scan: raidz expansion in progress since Tue Aug 12 02:00:00 2025
	2.40T / 5.26T copied at 180M/s, 45.67% done, 01:12:33 to go
config:

	NAME        STATE     READ WRITE CKSUM
	tank        ONLINE       0     0     0
	  raidz2-0  ONLINE       0     0     0
	    sdb     ONLINE       0     0     0
	    sdc     ONLINE       0     0     0
	    sdd     ONLINE       0     0     0
	    sde     ONLINE       0     0     0
	    sdf     ONLINE       0     0     0

errors: No known data errors
`

func TestParseStatusTextExpandRunning(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank", Vdevs: []model.Vdev{}}
	c.parseStatusText(statusExpandRunning, p)
	s := p.Scrub
	if s.State != "running" || s.Kind != "expand" {
		t.Fatalf("state=%q kind=%q, esperaba running/expand", s.State, s.Kind)
	}
	if s.Pct < 45.6 || s.Pct > 45.7 {
		t.Errorf("pct=%v, esperaba ~45.67", s.Pct)
	}
	if s.EtaSec != 3600+12*60+33 {
		t.Errorf("eta=%d, esperaba %d", s.EtaSec, 3600+12*60+33)
	}
	if gb(s.BytesDone) != "2.40T" || gb(s.BytesTotal) != "5.26T" {
		t.Errorf("bytes done=%s total=%s, esperaba 2.40T/5.26T", gb(s.BytesDone), gb(s.BytesTotal))
	}
	if len(p.RaidzVdevs) != 1 || p.RaidzVdevs[0] != "raidz2-0" {
		t.Errorf("raidz_vdevs=%v, esperaba [raidz2-0]", p.RaidzVdevs)
	}
}

// Fixture JSON de expansión: scan_stats.function RAIDZ_EXPAND (OpenZFS ≥ 2.3).
const statusJSONExpand = `{
  "output_version": {"command": "zpool status", "vers_major": 0, "vers_minor": 1},
  "pools": {
    "tank": {
      "name": "tank",
      "state": "ONLINE",
      "vdevs": {
        "tank": {
          "name": "tank", "vdev_type": "root", "state": "ONLINE",
          "vdevs": {
            "raidz2-0": {
              "name": "raidz2-0", "vdev_type": "raidz", "state": "ONLINE",
              "vdevs": {
                "sdb": {"name": "sdb", "vdev_type": "disk", "state": "ONLINE"},
                "sdc": {"name": "sdc", "vdev_type": "disk", "state": "ONLINE"},
                "sdd": {"name": "sdd", "vdev_type": "disk", "state": "ONLINE"}
              }
            }
          }
        }
      },
      "scan_stats": {
        "function": "RAIDZ_EXPAND",
        "state": "DSS_SCANNING",
        "percentage": 33.25,
        "total_secs_left": 1800,
        "errors": 0
      }
    }
  }
}`

func TestParseStatusJSONExpand(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank", Vdevs: []model.Vdev{}}
	if !c.parseStatusJSON([]byte(statusJSONExpand), p) {
		t.Fatal("parseStatusJSON devolvió false")
	}
	s := p.Scrub
	if s.State != "running" || s.Kind != "expand" {
		t.Fatalf("state=%q kind=%q, esperaba running/expand", s.State, s.Kind)
	}
	if s.Pct < 33.2 || s.Pct > 33.3 {
		t.Errorf("pct=%v, esperaba ~33.25", s.Pct)
	}
	if s.EtaSec != 1800 {
		t.Errorf("eta=%d, esperaba 1800", s.EtaSec)
	}
	if len(p.RaidzVdevs) != 1 || p.RaidzVdevs[0] != "raidz2-0" {
		t.Errorf("raidz_vdevs=%v, esperaba [raidz2-0]", p.RaidzVdevs)
	}
}
