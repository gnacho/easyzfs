// aux_vdevs_test.go — vdevs auxiliares (SLOG, L2ARC, special, dedup, repuestos)
// en los dos caminos de 'zpool status' (#259, #258).
//
// La forma de los fixtures no es inventada: en el JSON por defecto los grupos
// auxiliares son objetos HERMANOS de 'vdevs' dentro del pool, y en texto son
// secciones con cabecera propia. Ambas cosas están en cmd/zpool/zpool_main.c
// (vdev_stats_nvlist y el ensamblado del pool; print_class_vdevs,
// print_l2cache y print_spares para el texto).
package collectors

import (
	"testing"

	"easyzfs/internal/model"
)

func rolesByDev(p *model.Pool) map[string]string {
	m := map[string]string{}
	for _, v := range p.Vdevs {
		m[v.Dev] = v.Role
	}
	return m
}

// Datos en STRIPE con un SLOG en ESPEJO y un L2ARC. La cabecera de clase se
// imprime como "\t%s\t\n" y la de L2ARC como "\tcache".
const auxSectionsText = "  pool: tank\n" +
	" state: ONLINE\n" +
	"config:\n" +
	"\n" +
	"\tNAME           STATE     READ WRITE CKSUM\n" +
	"\ttank           ONLINE       0     0     0\n" +
	"\t  sda          ONLINE       0     0     0\n" +
	"\t  sdb          ONLINE       0     0     0\n" +
	"\tlogs\t\n" +
	"\t  mirror-1     ONLINE       0     0     0\n" +
	"\t    nvme0n1    ONLINE       0     0     0\n" +
	"\t    nvme1n1    ONLINE       0     0     0\n" +
	"\tcache\t\n" +
	"\t  nvme2n1      ONLINE       0     0     0\n" +
	"\n" +
	"errors: No known data errors\n"

// El fallo con consecuencia: un pool SIN redundancia se reportaba 'mirror'
// por culpa del SLOG en espejo, y recs.holdFor deja de frenar la sugerencia
// de sacar un disco justo en el pool donde sacarlo lo pierde todo.
func TestTextAuxSectionsDoNotGrantRedundancy(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	c.parseStatusText(auxSectionsText, p)
	if p.Topo != "stripe" {
		t.Errorf("topo = %q, esperaba stripe: los datos son sda y sdb sueltos, el espejo es el SLOG", p.Topo)
	}
	roles := rolesByDev(p)
	for dev, want := range map[string]string{
		"sda": "stripe", "sdb": "stripe",
		"nvme0n1": "log", "nvme1n1": "log",
		"nvme2n1": "cache",
	} {
		if roles[dev] != want {
			t.Errorf("rol de %s = %q, esperaba %q", dev, roles[dev], want)
		}
	}
}

// Un repuesto ya incorporado cuelga de un contenedor 'spare-N' junto al disco
// que cubre. Ese contenedor NO convierte en repuestos ni a sus dos hijos (uno
// es el disco de datos que está fallando) ni, en texto, a todo lo que se
// liste después de él.
const spareInTreeText = "  pool: tank\n" +
	" state: DEGRADED\n" +
	"config:\n" +
	"\n" +
	"\tNAME           STATE     READ WRITE CKSUM\n" +
	"\ttank           DEGRADED     0     0     0\n" +
	"\t  raidz2-0     DEGRADED     0     0     0\n" +
	"\t    sda        ONLINE       0     0     0\n" +
	"\t    spare-1    DEGRADED     0     0     0\n" +
	"\t      sdb      FAULTED      0     0    38  too many errors\n" +
	"\t      sdf      ONLINE       0     0     0\n" +
	"\t    sdc        ONLINE       0     0     0\n" +
	"\t    sdd        ONLINE       0     0     0\n" +
	"\tspares\t\n" +
	"\t  sdf          INUSE     currently in use\n" +
	"\n" +
	"errors: No known data errors\n"

func TestTextSpareContainerIsTransparent(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	c.parseStatusText(spareInTreeText, p)
	if p.Topo != "raidz2" {
		t.Errorf("topo = %q, esperaba raidz2", p.Topo)
	}
	roles := rolesByDev(p)
	for _, dev := range []string{"sda", "sdb", "sdc", "sdd", "sdf"} {
		if roles[dev] != "raidz2" {
			t.Errorf("rol de %s = %q, esperaba raidz2 (sdb es el disco que falla y sdf el repuesto que lo cubre; ninguno deja de pertenecer al raidz2)", dev, roles[dev])
		}
	}
}

// Forma REAL del JSON: los grupos auxiliares son hermanos de 'vdevs'.
const auxGroupsJSON = `{
  "output_version": {"command": "zpool status", "vers_major": 0, "vers_minor": 1},
  "pools": {"tank": {
    "name": "tank", "state": "ONLINE",
    "vdevs": {"tank": {"name": "tank", "vdev_type": "root", "state": "ONLINE", "vdevs": {
      "sda": {"name": "sda", "vdev_type": "disk", "state": "ONLINE", "class": "normal"},
      "sdb": {"name": "sdb", "vdev_type": "disk", "state": "ONLINE", "class": "normal"}
    }}},
    "logs": {"mirror-1": {"name": "mirror-1", "vdev_type": "mirror", "state": "ONLINE", "vdevs": {
      "nvme0n1": {"name": "nvme0n1", "vdev_type": "disk", "state": "ONLINE"},
      "nvme1n1": {"name": "nvme1n1", "vdev_type": "disk", "state": "ONLINE"}
    }}},
    "l2cache": {"nvme2n1": {"name": "nvme2n1", "vdev_type": "disk", "state": "ONLINE"}},
    "spares": {"sdz": {"name": "sdz", "vdev_type": "disk", "state": "AVAIL"}}
  }}
}`

// Antes del arreglo estos dispositivos no existían para la app: el árbol de
// 'vdevs' excluye los hijos con sesgo de asignación y los marcados como log,
// y los repuestos y el L2ARC nunca han colgado de él.
func TestJSONReadsAuxGroups(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if !c.parseStatusJSON([]byte(auxGroupsJSON), p) {
		t.Fatal("parseStatusJSON rechazó un JSON válido")
	}
	if p.Topo != "stripe" {
		t.Errorf("topo = %q, esperaba stripe", p.Topo)
	}
	roles := rolesByDev(p)
	for dev, want := range map[string]string{
		"sda": "stripe", "sdb": "stripe",
		"nvme0n1": "log", "nvme1n1": "log",
		"nvme2n1": "cache", "sdz": "spare",
	} {
		if roles[dev] != want {
			t.Errorf("rol de %s = %q, esperaba %q", dev, roles[dev], want)
		}
	}
	if len(p.Vdevs) != 6 {
		t.Errorf("%d dispositivos listados, esperaba 6: %v", len(p.Vdevs), roles)
	}
}

// Un repuesto que ya cubre un hueco de ESTE pool sale dos veces: en el árbol,
// dentro de 'spare-N', y en el objeto 'spares' con estado INUSE. Una sola
// entrada debe llegar a la lista, o la UI pinta el mismo disco dos veces (y
// con la misma clave de React) y ofrece dos botones de sustitución.
const spareInUseJSON = `{
  "pools": {"tank": {
    "name": "tank", "state": "DEGRADED",
    "vdevs": {"tank": {"name": "tank", "vdev_type": "root", "state": "DEGRADED", "vdevs": {
      "raidz2-0": {"name": "raidz2-0", "vdev_type": "raidz", "state": "DEGRADED", "vdevs": {
        "sda": {"name": "sda", "vdev_type": "disk", "state": "ONLINE"},
        "spare-1": {"name": "spare-1", "vdev_type": "spare", "state": "DEGRADED", "vdevs": {
          "sdb": {"name": "sdb", "vdev_type": "disk", "state": "FAULTED"},
          "sdf": {"name": "sdf", "vdev_type": "disk", "state": "ONLINE"}
        }},
        "sdc": {"name": "sdc", "vdev_type": "disk", "state": "ONLINE"}
      }}
    }}},
    "spares": {"sdf": {"name": "sdf", "vdev_type": "disk", "state": "INUSE"}}
  }}
}`

func TestJSONSpareInUseIsNotListedTwice(t *testing.T) {
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if !c.parseStatusJSON([]byte(spareInUseJSON), p) {
		t.Fatal("parseStatusJSON rechazó un JSON válido")
	}
	seen := map[string]int{}
	for _, v := range p.Vdevs {
		seen[v.Dev]++
	}
	if seen["sdf"] != 1 {
		t.Errorf("sdf aparece %d veces, esperaba 1: %v", seen["sdf"], rolesByDev(p))
	}
	if p.Topo != "raidz2" {
		t.Errorf("topo = %q, esperaba raidz2", p.Topo)
	}
	if got := rolesByDev(p)["sdb"]; got != "raidz2" {
		t.Errorf("rol de sdb = %q, esperaba raidz2: es el disco de datos que falla, no un repuesto", got)
	}
}

// Un repuesto compartido que está trabajando para OTRO pool aparece solo en la
// sección de repuestos, nunca en este árbol. El deduplicado no puede comérselo.
func TestJSONSpareInUseElsewhereIsKept(t *testing.T) {
	js := `{"pools": {"tank": {"name": "tank", "state": "ONLINE",
      "vdevs": {"tank": {"name": "tank", "vdev_type": "root", "state": "ONLINE", "vdevs": {
        "sda": {"name": "sda", "vdev_type": "disk", "state": "ONLINE"}
      }}},
      "spares": {"sdz": {"name": "sdz", "vdev_type": "disk", "state": "INUSE"}}}}}`
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if !c.parseStatusJSON([]byte(js), p) {
		t.Fatal("parseStatusJSON rechazó un JSON válido")
	}
	if got := rolesByDev(p)["sdz"]; got != "spare" {
		t.Errorf("rol de sdz = %q, esperaba spare: lo usa otro pool, pero sigue siendo un repuesto de este", got)
	}
}
