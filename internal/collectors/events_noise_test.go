package collectors

import (
	"fmt"
	"strings"
	"testing"
)

// #358: cada comando zfs genera un sysevent.fs.zfs.history_event (512 en dos
// horas en un host real). Ninguno produce alerta y ninguno debe acabar en el
// journal; una clase desconocida de verdad, sí, pero una sola vez.
func TestLosEventosSinAlertaNoInundanElJournal(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	c.since = 0
	var lineas []string
	c.logf = func(f string, a ...any) { lineas = append(lineas, fmt.Sprintf(f, a...)) }

	bloque := func(eid int, class string) string {
		return fmt.Sprintf("Dec 22 2026 22:17:02.196737530 %s\n"+
			"        class = \"%s\"\n        pool = \"tank\"\n"+
			"        time = 0x%x 0x0\n        eid = 0x%x\n", class, class, 1_800_000_000+eid, eid)
	}
	var b strings.Builder
	eid := 1
	for ; eid <= 5000; eid++ {
		b.WriteString(bloque(eid, "sysevent.fs.zfs.history_event") + "\n")
	}
	for _, class := range []string{"sysevent.fs.zfs.config_sync", "sysevent.fs.zfs.trim_start", "sysevent.fs.zfs.pool_import"} {
		b.WriteString(bloque(eid, class) + "\n")
		eid++
	}
	scanEvents(strings.NewReader(b.String()), func(s string) { c.onBlock(ctx, s) })
	if len(lineas) != 0 {
		t.Fatalf("%d líneas de log por eventos sin alerta del ciclo de vida, esperaba 0; la primera: %q",
			len(lineas), lineas[0])
	}

	// Una clase que no es de ciclo de vida y no se conoce: una línea, una vez.
	b.Reset()
	for i := 0; i < 100; i++ {
		b.WriteString(bloque(eid, "ereport.fs.zfs.clase_futura") + "\n")
		eid++
	}
	scanEvents(strings.NewReader(b.String()), func(s string) { c.onBlock(ctx, s) })
	if len(lineas) != 1 || !strings.Contains(lineas[0], "ereport.fs.zfs.clase_futura") {
		t.Fatalf("clase desconocida: %d líneas %q, esperaba exactamente 1 que la nombre", len(lineas), lineas)
	}
	if list, _ := al.List(ctx, 10); len(list) != 0 {
		t.Errorf("%d alertas por eventos que no deben alertar", len(list))
	}
}

// El tope: un flujo que invente clases no hace crecer el conjunto sin límite.
func TestElConjuntoDeClasesSinAlertaTieneTope(t *testing.T) {
	c := &EventsCollector{logf: func(string, ...any) {}}
	for i := 0; i < 10*maxClasesSinAlerta; i++ {
		c.sinAlertaLog(fmt.Sprintf("ereport.fs.zfs.inventada_%d", i), "tank")
	}
	if len(c.sinAlerta) > maxClasesSinAlerta {
		t.Errorf("el conjunto tiene %d clases, tope %d", len(c.sinAlerta), maxClasesSinAlerta)
	}
}
