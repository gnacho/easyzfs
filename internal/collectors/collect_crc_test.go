// collect_crc_test.go — el delta de CRC tiene que señalar al disco que se
// degrada, y solo a ese (#250). Ejercita collectOnce de verdad, con lsblk y
// smartctl falsos en PATH, porque el reparto de la culpa depende de cómo se
// recorre la colecta entera, no de applyCrcDelta por separado.
package collectors

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"easyzfs/internal/alerts"
	"easyzfs/internal/db"
	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/settings"
)

// fakeDiskTools pone un lsblk y un smartctl falsos en PATH. crc es el UDMA CRC
// que devuelve smartctl por dispositivo.
func fakeDiskTools(t *testing.T, lsblkJSON string, crc map[string]int, serials map[string]string) string {
	t.Helper()
	dir := t.TempDir()

	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("lsblk", fmt.Sprintf("cat <<'JSON'\n%s\nJSON\n", lsblkJSON))

	// smartctl -j <flags> /dev/sdX: el dispositivo es el último argumento.
	// El serial lo emite tal cual lo diría el firmware: parseSmartJSON pisa
	// con él al de lsblk, así que es ESTE el que acaba de clave en prevCRC.
	crcDir := filepath.Join(dir, "crc")
	if err := os.MkdirAll(crcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cases := ""
	for dev, n := range crc {
		setCRC(t, crcDir, dev, n)
		cases += fmt.Sprintf("    */%s) crc=$(cat %s/%s); ser=%q ;;\n", dev, crcDir, dev, serials[dev])
	}
	write("smartctl", `for a in "$@"; do last="$a"; done
crc=0
ser=""
case "$last" in
`+cases+`esac
cat <<JSON
{"model_name":"FAKE","serial_number":"$ser","smart_status":{"passed":true},
 "ata_smart_attributes":{"table":[{"id":199,"name":"UDMA_CRC_Error_Count","raw":{"value":$crc}}]}}
JSON
`)

	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	executil.SetSudoForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(false) })
	return crcDir
}

func setCRC(t *testing.T, crcDir, dev string, n int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(crcDir, dev), []byte(fmt.Sprint(n)), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newCrcCollector(t *testing.T) *SmartCollector {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	h := hub.NewHub()
	return NewSmartCollector(d, h, alerts.New(d, h, st), NewSensorsCollector(h, 0))
}

// Dos discos con el MISMO serial (puentes USB-SATA genéricos: citadel-01
// tiene uno con serial "000000002907"; imágenes de VM clonadas). Un
// acumulado de por vida que no crece no puede salir como crecimiento.
func TestCrcDeltaIgnoresASharedSerial(t *testing.T) {
	const ls = `{"blockdevices":[
  {"name":"sda","model":"A","serial":"000000002907","size":1000000,"type":"disk"},
  {"name":"sdb","model":"B","serial":"000000002907","size":1000000,"type":"disk"}]}`

	// sda limpio, sdb con un histórico de 40 que NO crece.
	fakeDiskTools(t, ls, map[string]int{"sda": 0, "sdb": 40},
		map[string]string{"sda": "000000002907", "sdb": "000000002907"})
	c := newCrcCollector(t)
	ctx := context.Background()

	// Tres pasadas: el fallo se repetía indefinidamente, no solo al arrancar.
	for pass := 1; pass <= 3; pass++ {
		if err := c.collectOnce(ctx); err != nil {
			t.Fatal(err)
		}
		for _, d := range c.Disks() {
			if d.CrcRecent != 0 {
				t.Errorf("pasada %d: %s acusa +%d errores nuevos sin que nada crezca (crc=%d)",
					pass, d.Dev, d.CrcRecent, d.CrcErrors)
			}
			if d.Smart != "ok" {
				t.Errorf("pasada %d: %s en %q: %s", pass, d.Dev, d.Smart, d.SmartDetail)
			}
		}
	}
}

// Con seriales únicos, el acumulado estable sigue sin ser accionable.
func TestCrcDeltaKeysOnAUniqueSerial(t *testing.T) {
	const ls = `{"blockdevices":[
  {"name":"sda","model":"A","serial":"AAA","size":1000000,"type":"disk"},
  {"name":"sdb","model":"B","serial":"BBB","size":1000000,"type":"disk"}]}`

	fakeDiskTools(t, ls, map[string]int{"sda": 0, "sdb": 40},
		map[string]string{"sda": "AAA", "sdb": "BBB"})
	c := newCrcCollector(t)

	for pass := 1; pass <= 2; pass++ {
		if err := c.collectOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
		for _, d := range c.Disks() {
			if d.CrcRecent != 0 || d.Smart != "ok" {
				t.Errorf("pasada %d: %s reciente=%d smart=%s, esperaba 0/ok",
					pass, d.Dev, d.CrcRecent, d.Smart)
			}
		}
	}
	if _, ok := c.prevCRC["serial:AAA"]; !ok {
		t.Errorf("un serial único debería seguir siendo la clave: prevCRC=%v", c.prevCRC)
	}
}

// La mitad grave: el disco que SÍ empieza a acumular (cable suelto) tiene que
// ser el que avisa, aunque comparta serial con un vecino de histórico más alto.
func TestCrcDeltaBlamesTheDiskThatGrows(t *testing.T) {
	const ls = `{"blockdevices":[
  {"name":"sda","model":"A","serial":"000000002907","size":1000000,"type":"disk"},
  {"name":"sdb","model":"B","serial":"000000002907","size":1000000,"type":"disk"}]}`

	crcDir := fakeDiskTools(t, ls, map[string]int{"sda": 0, "sdb": 40},
		map[string]string{"sda": "000000002907", "sdb": "000000002907"})
	c := newCrcCollector(t)
	ctx := context.Background()

	if err := c.collectOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// A sda se le suelta el cable: 7 errores nuevos de verdad.
	setCRC(t, crcDir, "sda", 7)
	if err := c.collectOnce(ctx); err != nil {
		t.Fatal(err)
	}

	for _, d := range c.Disks() {
		switch d.Dev {
		case "sda":
			if d.CrcRecent != 7 {
				t.Errorf("sda creció de 0 a 7 y reciente=%d: el aviso se pierde (%s)", d.CrcRecent, d.SmartDetail)
			}
			if d.Smart != "warn" {
				t.Errorf("sda creció de 0 a 7 y sigue en %q", d.Smart)
			}
		case "sdb":
			if d.CrcRecent != 0 {
				t.Errorf("sdb no cambió y acusa +%d: el aviso cae en el disco equivocado (%s)",
					d.CrcRecent, d.SmartDetail)
			}
		}
	}
}

// El motivo de usar el serial sigue en pie: mover un disco de bahía cambia su
// sdX, y el acumulado de por vida no puede contar como crecimiento por eso
// (caso real bigtank, 4-Ago-2026).
func TestCrcDeltaSurvivesABayChange(t *testing.T) {
	const before = `{"blockdevices":[
  {"name":"sda","model":"A","serial":"AAA","size":1000000,"type":"disk"}]}`

	fakeDiskTools(t, before, map[string]int{"sda": 40, "sdc": 40},
		map[string]string{"sda": "AAA", "sdc": "AAA"})
	c := newCrcCollector(t)
	ctx := context.Background()
	if err := c.collectOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// Mismo disco, misma cuenta, otra bahía: ahora lsblk lo llama sdc.
	const after = `{"blockdevices":[
  {"name":"sdc","model":"A","serial":"AAA","size":1000000,"type":"disk"}]}`
	fakeDiskTools(t, after, map[string]int{"sda": 40, "sdc": 40},
		map[string]string{"sda": "AAA", "sdc": "AAA"})
	if err := c.collectOnce(ctx); err != nil {
		t.Fatal(err)
	}

	for _, d := range c.Disks() {
		if d.CrcRecent != 0 {
			t.Errorf("tras cambiar de bahía, %s acusa +%d errores nuevos (%s)",
				d.Dev, d.CrcRecent, d.SmartDetail)
		}
	}
	if len(c.prevCRC) != 1 {
		t.Errorf("el disco retirado no se podó: prevCRC=%v", c.prevCRC)
	}
}
