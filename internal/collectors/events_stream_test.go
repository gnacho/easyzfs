// events_stream_test.go — troceado del flujo de 'zpool events -v -f' y filtro
// de la reproducción del búfer histórico (#260).
package collectors

import (
	"strings"
	"testing"
)

// Salida REAL de 'zpool events' SIN -v, copiada de un host con zfs-2.4.4: una
// línea por evento, sin pares clave=valor y sin la línea en blanco que separa
// los bloques. Era la invocación que usaba el colector, y con ella no llegaba
// ni un solo evento con class.
const eventsNoVerbose = "TIME                           CLASS\n" +
	"Dec 22 2026 22:17:02.196737530 sysevent.fs.zfs.history_event\n" +
	"Dec 22 2026 22:30:01.383896254 sysevent.fs.zfs.vdev_statechange\n" +
	"Dec 22 2026 22:30:01.384896232 ereport.fs.zfs.io\n"

// El bug de fondo era la invocación: el colector pedía 'zpool events -f', sin
// -v, y con esa salida no hay nada que parsear.
func TestEventsArgsRequireVerbose(t *testing.T) {
	args := eventsArgs()
	var verbose, follow bool
	for _, a := range args {
		switch a {
		case "-v":
			verbose = true
		case "-f":
			follow = true
		}
	}
	if !verbose {
		t.Errorf("args=%v: sin -v no hay carga útil ni separador de bloques", args)
	}
	if !follow {
		t.Errorf("args=%v: sin -f el proceso termina y el colector solo vería el histórico", args)
	}
}

func TestScanEventsNeedsVerboseOutput(t *testing.T) {
	var withClass int
	scanEvents(strings.NewReader(eventsNoVerbose), func(b string) {
		if parseEventBlock(b)["class"] != "" {
			withClass++
		}
	})
	if withClass != 0 {
		t.Fatalf("%d bloques con class: el fixture ya no representa la salida sin -v", withClass)
	}
	// Y con -v, la misma tubería entrega un bloque por evento, con su clase.
	var classes []string
	scanEvents(strings.NewReader(blkIOError+"\n"+blkStatechange+"\n"), func(b string) {
		classes = append(classes, parseEventBlock(b)["class"])
	})
	want := []string{"ereport.fs.zfs.io", "sysevent.fs.zfs.vdev_statechange"}
	if strings.Join(classes, ",") != strings.Join(want, ",") {
		t.Errorf("clases=%v, esperaba %v", classes, want)
	}
}

// Sin líneas en blanco no hay flush, y con -f tampoco hay EOF: el búfer
// retenía toda la salida del proceso mientras el daemon viviera (medido: 29
// MiB a 500.000 eventos). El techo corta por tamaño para que el bloque se
// entregue y el búfer vuelva a cero.
func TestScanEventsCapsBlockSize(t *testing.T) {
	line := "Dec 22 2026 22:17:02.196737530 sysevent.fs.zfs.history_event\n"
	var maxBlock, blocks int
	scanEvents(strings.NewReader(strings.Repeat(line, 20000)), func(b string) {
		blocks++
		if len(b) > maxBlock {
			maxBlock = len(b)
		}
	})
	if blocks < 2 {
		t.Fatalf("%d bloques: el flujo sin separadores no se está troceando", blocks)
	}
	if maxBlock > eventsMaxBlock+len(line) {
		t.Errorf("bloque máximo = %d bytes, el techo es %d", maxBlock, eventsMaxBlock)
	}
}

// 'zpool events -f' reproduce el búfer entero del kernel antes de seguir, así
// que sin frontera cada arranque del servicio levantaría una alerta por cada
// error que siga en el anillo (512 eventos en el host medido, el más viejo de
// horas antes).
func TestFreshDropsReplayedHistory(t *testing.T) {
	c := &EventsCollector{since: 1000} // epoch de arranque del colector
	cases := []struct {
		name     string
		ev       map[string]string
		want     bool
		wantLast uint64
	}{
		{"evento del arranque", map[string]string{"time": "0x3e8 0x0", "eid": "0x10"}, true, 0x10},
		{"mismo eid repetido tras reconectar", map[string]string{"time": "0x3e8 0x0", "eid": "0x10"}, false, 0x10},
		{"histórico anterior al arranque", map[string]string{"time": "0x1f4 0x0", "eid": "0x11"}, false, 0x11},
		{"eid ya consumido en la reproducción", map[string]string{"time": "0x3e9 0x0", "eid": "0x11"}, false, 0x11},
		{"evento nuevo", map[string]string{"time": "0x3e9 0x0", "eid": "0x12"}, true, 0x12},
	}
	for _, tc := range cases {
		if got := c.fresh(tc.ev); got != tc.want {
			t.Errorf("%s: fresh=%v, esperaba %v", tc.name, got, tc.want)
		}
		if c.lastEID != tc.wantLast {
			t.Errorf("%s: lastEID=%#x, esperaba %#x", tc.name, c.lastEID, tc.wantLast)
		}
	}
}

// Tubería completa, de la salida del proceso a la alerta: el tramo histórico
// que 'zpool events -f' reproduce al arrancar se descarta y el evento nuevo
// alerta, nombrando el disco.
func TestOnBlockPipelineDropsHistoryAndAlerts(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	// Frontera entre los dos eventos del fixture: blkIOError es de
	// 0x68999e51 y blkStatechange de 0x6899c640.
	c.since = 0x6899c000
	scanEvents(strings.NewReader(blkIOError+"\n"+blkStatechange+"\n"), func(b string) {
		c.onBlock(ctx, b)
	})
	list, err := al.List(ctx, 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("%d alertas, esperaba 1 (el ereport anterior al arranque se descarta): %+v", len(list), list)
	}
	if list[0].Target != "disks:sdc" {
		t.Errorf("target=%q, esperaba disks:sdc", list[0].Target)
	}
	if !strings.Contains(list[0].Source, "vdev_statechange") {
		t.Errorf("source=%q, esperaba el cambio de estado", list[0].Source)
	}
	// El texto nombra el disco como lo hace la UI: 'sdc', no '/dev/sdc1'.
	if !strings.Contains(list[0].Message, "sdc ") || strings.Contains(list[0].Message, "/dev/") {
		t.Errorf("mensaje=%q, esperaba el nombre corto del disco", list[0].Message)
	}
	if !strings.Contains(list[0].Message, "FAULTED") {
		t.Errorf("mensaje=%q, esperaba el estado del vdev", list[0].Message)
	}
}

// Un evento sin 'time' ni 'eid' se procesa: perder un aviso real es peor que
// repetir uno, y el deduplicado del Alerter cubre la repetición.
func TestFreshFailsOpen(t *testing.T) {
	c := &EventsCollector{since: 1 << 40}
	for _, ev := range []map[string]string{
		{},
		{"class": "ereport.fs.zfs.io"},
		{"time": "vete a saber"},
		{"time": "0xzz 0x0"},
	} {
		if !c.fresh(ev) {
			t.Errorf("descartado un evento sin marca de tiempo utilizable: %v", ev)
		}
	}
}

// NewEventsCollector fija la frontera al crearse, no en cada reconexión: si
// 'zpool events' muere y vuelve, lo ocurrido durante la caída sí debe avisar.
func TestNewEventsCollectorSetsCutoff(t *testing.T) {
	c := NewEventsCollector(nil)
	if c.since <= 0 {
		t.Fatalf("since=%d: sin frontera, el arranque reproduciría el búfer entero", c.since)
	}
}
