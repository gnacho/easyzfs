package collectors

import (
	"fmt"
	"strings"
	"testing"
)

// bloqueVdev / bloquePool — eventos con la forma de 'zpool events -v'.
func bloqueVdev(eid int, class, pool, dev, state string) string {
	b := fmt.Sprintf("Dec 22 2026 22:17:02.1 %s\n        class = \"%s\"\n        pool = \"%s\"\n"+
		"        vdev_path = \"/dev/%s1\"\n", class, class, pool, dev)
	if state != "" {
		b += fmt.Sprintf("        vdev_state = \"%s\"\n", state)
	}
	return b + fmt.Sprintf("        time = 0x%x 0x0\n        eid = 0x%x\n", 1_800_000_000+eid, eid)
}

func bloquePool(eid int, class, pool string) string {
	return fmt.Sprintf("Dec 22 2026 22:17:02.1 %s\n        class = \"%s\"\n        pool = \"%s\"\n"+
		"        time = 0x%x 0x0\n        eid = 0x%x\n", class, class, pool, 1_800_000_000+eid, eid)
}

// #365: con source "zed.<class>" el FAULTED de sdc en 'backup' reescribía la
// alerta de sdb en 'tank': una sola alerta, sin notificar, con target sdb y
// texto de sdc. Cada disco tiene que tener la suya, con texto y destino
// coherentes.
func TestDosDiscosQueFallanTienenCadaUnoSuAlerta(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	c.since = 0
	const sc = "sysevent.fs.zfs.vdev_statechange"
	c.onBlock(ctx, bloqueVdev(1, sc, "tank", "sdb", "FAULTED"))
	c.onBlock(ctx, bloqueVdev(2, sc, "backup", "sdc", "FAULTED"))
	c.onBlock(ctx, bloqueVdev(3, "ereport.fs.zfs.io", "tank", "sdb", ""))
	c.onBlock(ctx, bloqueVdev(4, "ereport.fs.zfs.io", "backup", "sdd", ""))
	// Repetición del MISMO disco: sigue deduplicándose.
	c.onBlock(ctx, bloqueVdev(5, "ereport.fs.zfs.io", "tank", "sdb", ""))

	list, err := al.List(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 4 {
		t.Fatalf("%d alertas, esperaba 4 (2 FAULTED + 2 E/S, la repetición de sdb no cuenta): %+v", len(list), list)
	}
	for _, a := range list {
		dev := strings.TrimPrefix(a.Target, "disks:")
		if !strings.Contains(a.Message, dev+" ") {
			t.Errorf("alerta %d: target %s pero el texto habla de otro disco: %q", a.ID, a.Target, a.Message)
		}
	}
}

// Los eventos de pool (fin de scrub, resilver) se separan por pool.
func TestElFinDeScrubDeDosPoolsSonDosAlertas(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	c.since = 0
	c.onBlock(ctx, bloquePool(1, "sysevent.fs.zfs.scrub_finish", "tank"))
	c.onBlock(ctx, bloquePool(2, "sysevent.fs.zfs.scrub_finish", "backup"))
	list, err := al.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("%d alertas de fin de scrub para dos pools, esperaba 2: %+v", len(list), list)
	}
}
