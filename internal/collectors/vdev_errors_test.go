// vdev_errors_test.go — contadores READ/WRITE/CKSUM por dispositivo (#254).
//
// El detalle que gobierna estos tests: zpool NO imprime enteros. Pasa los tres
// contadores por zfs_nicenum en base 1024 (cmd/zpool/zpool_main.c, tanto en la
// columna de texto como en el JSON), así que a partir de 1024 llegan como
// "1.02K". Leerlos con un parser de enteros devuelve cero justo cuando el
// disco está peor.
package collectors

import (
	"testing"

	"easyzfs/internal/model"
)

func vdevByDev(t *testing.T, p *model.Pool, dev string) model.Vdev {
	t.Helper()
	for _, v := range p.Vdevs {
		if v.Dev == dev {
			return v
		}
	}
	t.Fatalf("no hay vdev %q en %+v", dev, p.Vdevs)
	return model.Vdev{}
}

const statusJSONWithErrors = `{
  "output_version": {"command": "zpool status", "vers_major": 0, "vers_minor": 1},
  "pools": {
    "tank": {
      "name": "tank",
      "state": "DEGRADED",
      "vdevs": {
        "tank": {
          "name": "tank", "vdev_type": "root", "state": "DEGRADED",
          "vdevs": {
            "mirror-0": {
              "name": "mirror-0", "vdev_type": "mirror", "state": "DEGRADED",
              "read_errors": "0", "write_errors": "0", "checksum_errors": "1.02K",
              "vdevs": {
                "sda": {
                  "name": "sda", "vdev_type": "disk", "state": "ONLINE", "class": "normal",
                  "read_errors": "0", "write_errors": "0", "checksum_errors": "1.02K",
                  "slow_ios": "0"
                },
                "sdb": {
                  "name": "sdb", "vdev_type": "disk", "state": "DEGRADED", "class": "normal",
                  "read_errors": "37", "write_errors": "2", "checksum_errors": "0",
                  "slow_ios": "0"
                }
              }
            }
          }
        }
      }
    }
  }
}`

// Caso central: un disco ONLINE con 1.02K errores de checksum. ZFS no lo
// degrada hasta superar su umbral interno, así que el estado no delata nada y
// el contador es el único aviso.
func TestParseStatusJSONReadsErrorCounters(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if ok := c.parseStatusJSON([]byte(statusJSONWithErrors), p); !ok {
		t.Fatal("parseStatusJSON rechazó un JSON válido")
	}
	sda := vdevByDev(t, p, "sda")
	if sda.Status != "ONLINE" {
		t.Errorf("sda.Status = %q, esperaba ONLINE (el disco con errores sigue online)", sda.Status)
	}
	// 1.02 * 1024 = 1044,48. Lo que importa es que sea del orden de mil y no
	// cero; el valor exacto lo perdió zpool al abreviar, no nosotros.
	if sda.CksumErrors < 1000 {
		t.Errorf("sda.CksumErrors = %d, esperaba ~1044 desde \"1.02K\"", sda.CksumErrors)
	}
	if sda.ReadErrors != 0 || sda.WriteErrors != 0 {
		t.Errorf("sda read/write = %d/%d, esperaba 0/0", sda.ReadErrors, sda.WriteErrors)
	}

	sdb := vdevByDev(t, p, "sdb")
	if sdb.ReadErrors != 37 || sdb.WriteErrors != 2 || sdb.CksumErrors != 0 {
		t.Errorf("sdb = %d/%d/%d, esperaba 37/2/0", sdb.ReadErrors, sdb.WriteErrors, sdb.CksumErrors)
	}
}

// Formato real de la columna: "%5s" por contador (zpool_main.c), de ahí el
// relleno a la izquierda.
const statusTextWithErrors = "  pool: tank\n" +
	" state: DEGRADED\n" +
	"config:\n" +
	"\n" +
	"\tNAME        STATE     READ WRITE CKSUM\n" +
	"\ttank        DEGRADED     0     0 1.02K\n" +
	"\t  mirror-0  DEGRADED     0     0 1.02K\n" +
	"\t    sda     ONLINE       0     0 1.02K\n" +
	"\t    sdb     DEGRADED    37     2     0\n" +
	"\n" +
	"errors: No known data errors\n"

// El camino de texto es el único disponible por debajo de zfs 2.3, donde no
// existe 'zpool status -j', o sea la mayoría del parque instalado.
func TestParseStatusTextReadsErrorCounters(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	c.parseStatusText(statusTextWithErrors, p)
	if len(p.Vdevs) != 2 {
		t.Fatalf("esperaba 2 discos, hay %d: %+v", len(p.Vdevs), p.Vdevs)
	}
	sda := vdevByDev(t, p, "sda")
	if sda.CksumErrors < 1000 {
		t.Errorf("sda.CksumErrors = %d, esperaba ~1044 desde la columna \"1.02K\"", sda.CksumErrors)
	}
	sdb := vdevByDev(t, p, "sdb")
	if sdb.ReadErrors != 37 || sdb.WriteErrors != 2 || sdb.CksumErrors != 0 {
		t.Errorf("sdb = %d/%d/%d, esperaba 37/2/0", sdb.ReadErrors, sdb.WriteErrors, sdb.CksumErrors)
	}
}

// Guarda de regresión de la regex: al abrir los contadores a captura se dejó
// de exigir que fueran enteros. Si alguien vuelve a exigirlo, una fila con
// contadores abreviados deja de casar y el disco DESAPARECE de la lista, que
// es mucho peor que no tener contadores.
func TestVdevLineMatchesAbbreviatedCounters(t *testing.T) {
	for _, line := range []string{
		"\t    sda     ONLINE       0     0     0",
		"\t    sda     ONLINE      1K     0     0",
		"\t    sda     ONLINE   1.02K  2.5K  9.99K",
	} {
		m := vdevLineRe.FindStringSubmatch(line)
		if m == nil {
			t.Errorf("no casa la fila %q: el disco se perdería", line)
			continue
		}
		if m[2] != "sda" || m[3] != "ONLINE" {
			t.Errorf("%q: name=%q state=%q", line, m[2], m[3])
		}
	}
}
