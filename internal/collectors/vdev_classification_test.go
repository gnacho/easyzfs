package collectors

import (
	"encoding/json"
	"testing"

	"easyzfs/internal/model"
)

// buildPoolJSON arma una salida de 'zpool status -j' con los hijos dados
// colgando del vdev raíz.
func buildPoolJSON(t *testing.T, children map[string]any) []byte {
	t.Helper()
	return buildPoolJSONWithAux(t, children, nil)
}

// buildPoolJSONWithAux añade grupos auxiliares con la forma REAL: objetos
// hermanos de 'vdevs' dentro del pool ("logs", "special", "dedup", "l2cache",
// "spares"), no hijos del árbol de datos. zpool excluye de ese árbol a los
// hijos con sesgo de asignación y a los marcados como log, y los repuestos y
// el L2ARC nunca han colgado de él (zpool_main.c, vdev_stats_nvlist y el
// ensamblado del objeto del pool).
func buildPoolJSONWithAux(t *testing.T, children map[string]any, groups map[string]map[string]any) []byte {
	t.Helper()
	root := map[string]any{
		"name": "tank", "vdev_type": "root", "state": "ONLINE", "vdevs": children,
	}
	pool := map[string]any{
		"name": "tank", "state": "ONLINE", "vdevs": map[string]any{"tank": root},
	}
	for k, v := range groups {
		pool[k] = v
	}
	js, err := json.Marshal(map[string]any{"pools": map[string]any{"tank": pool}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return js
}

func leaf(name, class string) map[string]any {
	m := map[string]any{"name": name, "vdev_type": "disk", "state": "ONLINE"}
	if class != "" {
		m["class"] = class
	}
	return m
}

func parsePool(t *testing.T, js []byte) *model.Pool {
	t.Helper()
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	if !c.parseStatusJSON(js, p) {
		t.Fatalf("parseStatusJSON devolvió false")
	}
	return p
}

func rolesOf(p *model.Pool) map[string]string {
	m := map[string]string{}
	for _, v := range p.Vdevs {
		m[v.Dev] = v.Role
	}
	return m
}

// Un vdev auxiliar en espejo (SLOG, special, dedup) NO da redundancia a los
// datos. Antes del arreglo 'topoFromRoles' lo contaba y un pool stripe se
// reportaba como 'mirror', con lo que recs dejaba de retener el consejo de
// sustituir disco en un pool donde perderlo lo pierde todo.
func TestAuxMirrorDoesNotGrantRedundancy(t *testing.T) {
	for group, role := range map[string]string{"logs": "log", "special": "special", "dedup": "dedup"} {
		aux := map[string]any{"mirror-2": map[string]any{
			"name": "mirror-2", "vdev_type": "mirror", "state": "ONLINE",
			"vdevs": map[string]any{"a": leaf("nvme0n1", ""), "b": leaf("nvme1n1", "")},
		}}
		p := parsePool(t, buildPoolJSONWithAux(t,
			map[string]any{"d1": leaf("sda", ""), "d2": leaf("sdb", "")},
			map[string]map[string]any{group: aux}))
		if p.Topo != "stripe" {
			t.Errorf("%s: datos sin redundancia reportados como topo=%q", group, p.Topo)
		}
		if got := rolesOf(p)["nvme0n1"]; got != role {
			t.Errorf("%s: rol del disco auxiliar = %q, se esperaba %q", group, got, role)
		}
		if len(p.Vdevs) != 4 {
			t.Errorf("%s: %d discos listados, se esperaban 4", group, len(p.Vdevs))
		}
	}
}

// El nombre de un disco (etiqueta de partición, by-id) no debe decidir el rol
// ni la topología del pool.
func TestDiskNameDoesNotHijackTopology(t *testing.T) {
	for _, disk := range []string{
		"ata-WDC_WD40EFRX_0001", // control
		"mirror-de-fotos",
		"backup-raidz2-viejo",
		"zfs-cache-nvme",
		"zfs-logs-backup-01",
		"ata-SpareMax_SM2_0001",
	} {
		p := parsePool(t, buildPoolJSON(t, map[string]any{
			"a": leaf(disk, ""), "b": leaf("ata-WDC_WD40EFRX_0002", ""),
		}))
		if p.Topo != "stripe" {
			t.Errorf("%s: pool sin redundancia reportado como topo=%q", disk, p.Topo)
		}
		if got := rolesOf(p)[disk]; got != "stripe" {
			t.Errorf("%s: rol = %q, se esperaba stripe", disk, got)
		}
	}
}

// Mismo ataque por el fallback de texto, donde además el disco mal clasificado
// desaparecía de la lista (el parser hacía 'continue' al verlo contenedor).
func TestTextFallbackKeepsEveryDisk(t *testing.T) {
	for _, disk := range []string{
		"ata-WDC_WD40EFRX_0001", // control
		"zfs-logs-backup-01",
		"mirror-de-fotos",
		"backup-raidz2-viejo",
	} {
		out := "  pool: tank\n state: ONLINE\nconfig:\n\n\tNAME        STATE     READ WRITE CKSUM\n" +
			"\ttank        ONLINE       0     0     0\n" +
			"\t  " + disk + "  ONLINE       0     0     0\n" +
			"\t  ata-WDC_WD40EFRX_0002  ONLINE       0     0     0\n\nerrors: No known data errors\n"
		c := &ZpoolCollector{}
		p := &model.Pool{Name: "tank"}
		c.parseStatusText(out, p)
		if len(p.Vdevs) != 2 {
			t.Errorf("%s: %d discos listados, se esperaban 2 (%v)", disk, len(p.Vdevs), rolesOf(p))
		}
		if p.Topo != "stripe" {
			t.Errorf("%s: topo=%q, se esperaba stripe", disk, p.Topo)
		}
	}
}

// El fallback de texto SÍ debe reconocer los contenedores de verdad.
func TestTextFallbackStillDetectsContainers(t *testing.T) {
	out := "  pool: tank\n state: ONLINE\nconfig:\n\n\tNAME        STATE     READ WRITE CKSUM\n" +
		"\ttank        ONLINE       0     0     0\n" +
		"\t  raidz2-0  ONLINE       0     0     0\n" +
		"\t    sda     ONLINE       0     0     0\n" +
		"\t    sdb     ONLINE       0     0     0\n\nerrors: No known data errors\n"
	c := &ZpoolCollector{}
	p := &model.Pool{Name: "tank"}
	c.parseStatusText(out, p)
	if p.Topo != "raidz2" {
		t.Fatalf("topo=%q, se esperaba raidz2", p.Topo)
	}
	if len(p.Vdevs) != 2 {
		t.Fatalf("%d discos, se esperaban 2", len(p.Vdevs))
	}
	if len(p.RaidzVdevs) != 1 || p.RaidzVdevs[0] != "raidz2-0" {
		t.Fatalf("RaidzVdevs=%v, se esperaba [raidz2-0]", p.RaidzVdevs)
	}
}

// Tipos canónicos tal y como los emite OpenZFS: el vdev_type va SIN nivel de
// paridad ('raidz', 'draid') y el nivel está en el nombre del contenedor.
func TestCanonicalVdevTypes(t *testing.T) {
	cases := []struct {
		cname, ctype, wantTopo string
	}{
		{"mirror-0", "mirror", "mirror"},
		{"anymirror-0", "anymirror", "mirror"},
		{"raidz1-0", "raidz", "raidz1"},
		{"raidz2-0", "raidz", "raidz2"},
		{"raidz3-0", "raidz", "raidz3"},
		{"draid1:2d:4c:0s-0", "draid", "draid1"},
		{"draid2:4d:6c:1s-0", "draid", "draid2"},
		{"draid3:4d:8c:1s-0", "draid", "draid3"},
		// Tolerancia: nivel en el tipo (fixtures y salidas no canónicas).
		{"raidz2-0", "raidz2", "raidz2"},
	}
	for _, tc := range cases {
		cont := map[string]any{
			"name": tc.cname, "vdev_type": tc.ctype, "state": "ONLINE",
			"vdevs": map[string]any{"a": leaf("sda", ""), "b": leaf("sdb", "")},
		}
		p := parsePool(t, buildPoolJSON(t, map[string]any{tc.cname: cont}))
		if p.Topo != tc.wantTopo {
			t.Errorf("%s/%s: topo=%q, se esperaba %q", tc.cname, tc.ctype, p.Topo, tc.wantTopo)
		}
		if got := rolesOf(p)["sda"]; got != tc.wantTopo {
			t.Errorf("%s/%s: rol del disco=%q, se esperaba %q", tc.cname, tc.ctype, got, tc.wantTopo)
		}
	}
}

// Los dispositivos auxiliares se identifican por el GRUPO en el que zpool los
// publica, nunca por su nombre: un SLOG real se llama
// 'nvme-Samsung_980_1TB-part1', sin la palabra 'log' por ninguna parte.
func TestAuxDevicesClassifiedByGroup(t *testing.T) {
	children := map[string]any{
		"raidz1-0": map[string]any{
			"name": "raidz1-0", "vdev_type": "raidz", "state": "ONLINE",
			"vdevs": map[string]any{"a": leaf("sda", ""), "b": leaf("sdb", ""), "c": leaf("sdc", "")},
		},
	}
	p := parsePool(t, buildPoolJSONWithAux(t, children, map[string]map[string]any{
		"logs":    {"slog": leaf("nvme-Samsung_980_1TB-part1", "")},
		"l2cache": {"l2arc": leaf("nvme-Samsung_980_1TB-part2", "")},
		"spares":  {"hot": leaf("ata-WDC_WD40EFRX_0009", "")},
	}))
	if p.Topo != "raidz1" {
		t.Fatalf("topo=%q, se esperaba raidz1", p.Topo)
	}
	roles := rolesOf(p)
	want := map[string]string{
		"nvme-Samsung_980_1TB-part1": "log",
		"nvme-Samsung_980_1TB-part2": "cache",
		"ata-WDC_WD40EFRX_0009":      "spare",
		"sda":                        "raidz1",
	}
	for dev, w := range want {
		if roles[dev] != w {
			t.Errorf("%s: rol=%q, se esperaba %q", dev, roles[dev], w)
		}
	}
}

// dRAID tiene redundancia: reportarlo como 'stripe' silenciaba todas las
// recomendaciones de sustitución del pool y mentía en la topología.
func TestDraidIsNotStripe(t *testing.T) {
	cont := map[string]any{
		"name": "draid2:4d:6c:1s-0", "vdev_type": "draid", "state": "ONLINE",
		"vdevs": map[string]any{"a": leaf("sda", ""), "b": leaf("sdb", "")},
	}
	p := parsePool(t, buildPoolJSON(t, map[string]any{"draid2:4d:6c:1s-0": cont}))
	if p.Topo == "stripe" {
		t.Fatal("pool dRAID reportado como stripe (sin redundancia)")
	}
	if p.Topo != "draid2" {
		t.Fatalf("topo=%q, se esperaba draid2", p.Topo)
	}
}
