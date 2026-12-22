// events_test.go — parser de bloques de 'zpool events -f' y mapeo a alertas.
package collectors

import (
	"context"
	"strings"
	"testing"

	"easyzfs/internal/alerts"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/settings"
)

// Bloques con la estructura REAL de 'zpool events -v', copiada de un host con
// zfs-2.4.4 y completada con el formato del propio zpool: el 'detector' es un
// nvlist embebido que abre todo ereport y repite 'pool' y 'vdev' como GUID
// numérico (include/sys/fm/protocol.h), 'vdev_state' sale como
// '"FAULTED" (0x7)' porque zpool_do_events_nvprint traduce ese campo, el
// dispositivo viaja en 'vdev_path', y cada evento cierra con 'time' y 'eid'.
const (
	blkIOError = `Aug 11 2025 13:27:13.442300254 ereport.fs.zfs.io
        class = "ereport.fs.zfs.io"
        ena = 0x2c1b4d2a00400001
        detector = (embedded nvlist)
                version = 0x0
                scheme = "zfs"
                pool = 0x91a2b3c4d5e6f708
                vdev = 0x1a2b3c4d5e6f7089
        (end detector)
        pool = "tank"
        pool_guid = 0x91a2b3c4d5e6f708
        pool_state = 0x0
        vdev_guid = 0x1a2b3c4d5e6f7089
        vdev_type = "disk"
        vdev_path = "/dev/sdb1"
        zio_err = 0x5
        time = 0x68999e51 0x1a5ab8de
        eid = 0x2a
`
	blkChecksum = `Aug 11 2025 14:02:41.112233445 ereport.fs.zfs.checksum
        class = "ereport.fs.zfs.checksum"
        detector = (embedded nvlist)
                version = 0x0
                scheme = "zfs"
                pool = 0x91a2b3c4d5e6f708
                vdev = 0x2b3c4d5e6f708192
        (end detector)
        pool = "tank"
        vdev_type = "disk"
        vdev_path = "/dev/nvme0n1p2"
        cksum_algorithm = "fletcher4"
        cksum_expected = 0x1122
        cksum_actual = 0x3344
        time = 0x6899a681 0x6b0e8c5
        eid = 0x2b
`
	blkResilverFinish = `Aug 11 2025 15:10:02.998877665 sysevent.fs.zfs.resilver_finish
        class = "sysevent.fs.zfs.resilver_finish"
        pool = "ssd"
        pool_guid = 0xaaaabbbbccccdddd
        pool_state = 0x0
        pool_context = 0x1
        time = 0x6899b05a 0x3b85e61
        eid = 0x2c
`
	// Sin 'errors': dsl_scan.c emite este evento con el nvlist auxiliar a NULL,
	// así que el recuento de errores del scrub no viaja en él.
	blkScrubFinish = `Aug 11 2025 02:00:41.556677889 sysevent.fs.zfs.scrub_finish
        class = "sysevent.fs.zfs.scrub_finish"
        pool = "tank"
        pool_guid = 0x91a2b3c4d5e6f708
        time = 0x68990d89 0x212a6c1
        eid = 0x2d
`
	blkStatechange = `Aug 11 2025 16:44:00.123456789 sysevent.fs.zfs.vdev_statechange
        class = "sysevent.fs.zfs.vdev_statechange"
        pool = "tank"
        pool_guid = 0x91a2b3c4d5e6f708
        vdev_guid = 0x3c4d5e6f708192a3
        vdev_path = "/dev/sdc1"
        vdev_state = "FAULTED" (0x7)
        vdev_laststate = "ONLINE" (0x7)
        time = 0x6899c640 0x75bcd15
        eid = 0x2e
`
	blkConfigSync = `Aug 11 2025 17:00:00.111111111 sysevent.fs.zfs.config_sync
        class = "sysevent.fs.zfs.config_sync"
        pool = "tank"
        time = 0x6899ca00 0x69f6bc7
        eid = 0x2f
`
)

func TestParseEventBlock(t *testing.T) {
	ev := parseEventBlock(blkIOError)
	if ev["class"] != "ereport.fs.zfs.io" {
		t.Errorf("class=%q", ev["class"])
	}
	// 'pool' aparece dos veces en el bloque: como GUID dentro del detector y
	// como nombre en el payload. El nvlist embebido se salta entero, así que
	// gana el nombre.
	if ev["pool"] != "tank" || ev["vdev_path"] != "/dev/sdb1" {
		t.Errorf("pool=%q vdev_path=%q", ev["pool"], ev["vdev_path"])
	}
	if ev["vdev"] != "" || ev["scheme"] != "" {
		t.Errorf("el detector contamina el payload: vdev=%q scheme=%q", ev["vdev"], ev["scheme"])
	}
	if ev["eid"] != "0x2a" || ev["time"] != "0x68999e51 0x1a5ab8de" {
		t.Errorf("eid=%q time=%q (time es un array de dos enteros)", ev["eid"], ev["time"])
	}
	// vdev_state llega como '"FAULTED" (0x7)': zpool traduce el entero y deja
	// el valor crudo detrás, entre paréntesis.
	ev = parseEventBlock(blkStatechange)
	if ev["vdev_state"] != "FAULTED" || ev["vdev_path"] != "/dev/sdc1" {
		t.Errorf("vdev_path=%q state=%q", ev["vdev_path"], ev["vdev_state"])
	}
}

func TestDevShort(t *testing.T) {
	cases := map[string]string{
		"/dev/sdb1": "sdb", "sdc1": "sdc", "nvme0n1p2": "nvme0n1",
		"ata-WDC_WD40-part3": "ata-WDC_WD40", "mmcblk0p1": "mmcblk0",
		"8ab95469-uuid": "8ab95469-uuid",
	}
	for in, want := range cases {
		if got := devShort(in); got != want {
			t.Errorf("devShort(%q)=%q, esperaba %q", in, got, want)
		}
	}
}

func TestScanEventsSplit(t *testing.T) {
	in := blkIOError + "\n" + blkConfigSync
	var blocks []string
	scanEvents(strings.NewReader(in), func(b string) { blocks = append(blocks, b) })
	if len(blocks) != 2 {
		t.Fatalf("bloques=%d, esperaba 2", len(blocks))
	}
	if !strings.Contains(blocks[0], "ereport.fs.zfs.io") || !strings.Contains(blocks[1], "config_sync") {
		t.Errorf("bloques inesperados: %q | %q", blocks[0], blocks[1])
	}
}

// setupEventsAlerter — Alerter real sobre SQLite en memoria para inspeccionar
// las alertas generadas por dispatch.
func setupEventsAlerter(t *testing.T) (*EventsCollector, *alerts.Alerter, context.Context) {
	t.Helper()
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	al := alerts.New(d, hub.NewHub(), st)
	return NewEventsCollector(al), al, context.Background()
}

func dispatchBlock(c *EventsCollector, ctx context.Context, blk string) {
	c.dispatch(ctx, parseEventBlock(blk))
}

func TestDispatchAlerts(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	dispatchBlock(c, ctx, blkIOError)
	dispatchBlock(c, ctx, blkChecksum)
	dispatchBlock(c, ctx, blkResilverFinish)
	dispatchBlock(c, ctx, blkScrubFinish)
	dispatchBlock(c, ctx, blkStatechange)
	dispatchBlock(c, ctx, blkConfigSync) // ruido: sin alerta

	// El dedupe puede tardar nada; las inserciones son síncronas.
	list, err := al.List(ctx, 50)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	byLevel := map[string]int{}
	var ioAlert, cksAlert, resAlert, scrubAlert, stAlert string
	for _, a := range list {
		byLevel[a.Level]++
		switch {
		case strings.Contains(a.Source, "ereport.fs.zfs.io"):
			ioAlert = a.Target
		case strings.Contains(a.Source, "checksum"):
			cksAlert = a.Target
		case strings.Contains(a.Source, "resilver_finish"):
			resAlert = a.Target
			if a.Level != "info" {
				t.Errorf("resilver_finish level=%s, esperaba info", a.Level)
			}
		case strings.Contains(a.Source, "scrub_finish"):
			scrubAlert = a.Target
			if a.Level != "info" {
				t.Errorf("scrub_finish level=%s, esperaba info: el evento no dice cuántos errores hubo", a.Level)
			}
		case strings.Contains(a.Source, "vdev_statechange"):
			stAlert = a.Target
			if a.Level != "crit" {
				t.Errorf("vdev_statechange level=%s, esperaba crit", a.Level)
			}
		}
	}
	if ioAlert != "disks:sdb" {
		t.Errorf("io target=%q, esperaba disks:sdb", ioAlert)
	}
	if cksAlert != "disks:nvme0n1" {
		t.Errorf("checksum target=%q, esperaba disks:nvme0n1", cksAlert)
	}
	if resAlert != "pools:ssd" {
		t.Errorf("resilver target=%q, esperaba pools:ssd", resAlert)
	}
	if scrubAlert != "pools:tank" {
		t.Errorf("scrub target=%q, esperaba pools:tank", scrubAlert)
	}
	if stAlert != "disks:sdc" {
		t.Errorf("statechange target=%q, esperaba disks:sdc", stAlert)
	}
	if byLevel["crit"] != 3 || byLevel["warn"] != 0 || byLevel["info"] != 2 {
		t.Errorf("niveles=%v (esperaba crit=3 info=2; config_sync no alerta)", byLevel)
	}
}

func TestDispatchScrubFinish(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	dispatchBlock(c, ctx, blkScrubFinish)
	list, _ := al.List(ctx, 50)
	if len(list) != 1 {
		t.Fatalf("alertas=%d, esperaba 1", len(list))
	}
	if list[0].Level != "info" || list[0].Target != "pools:tank" {
		t.Errorf("level=%s target=%s, esperaba info en pools:tank", list[0].Level, list[0].Target)
	}
	// Reenviar el mismo evento: dedupe por source+message (sin repetidos).
	dispatchBlock(c, ctx, blkScrubFinish)
	list, _ = al.List(ctx, 50)
	if len(list) != 1 {
		t.Fatalf("tras reenvío alertas=%d, esperaba 1 (dedupe)", len(list))
	}
}

// Un disco arrancado en caliente emite vdev_statechange con REMOVED o UNAVAIL,
// no con FAULTED. El filtro anterior ('state == "FAULTED" || state ==
// "DEGRADED"') los dejaba pasar sin alerta (issue #223).
func TestDispatchVdevStateChangeNonFaulted(t *testing.T) {
	cases := map[string]string{
		"REMOVED": "crit", "UNAVAIL": "crit", "DEGRADED": "crit",
		"OFFLINE": "warn", "SPLIT": "warn",
	}
	for state, want := range cases {
		c, al, ctx := setupEventsAlerter(t)
		dispatchBlock(c, ctx, `Aug 11 2025 16:44:00.123456789 sysevent.fs.zfs.vdev_statechange
        class = "sysevent.fs.zfs.vdev_statechange"
        pool = "tank"
        vdev = "/dev/sdc1"
        vdev_state = "`+state+`"
`)
		list, err := al.List(ctx, 10)
		if err != nil {
			t.Fatalf("%s: list: %v", state, err)
		}
		if len(list) != 1 {
			t.Errorf("%s: %d alertas, se esperaba 1", state, len(list))
			continue
		}
		if list[0].Level != want {
			t.Errorf("%s: level=%s, se esperaba %s", state, list[0].Level, want)
		}
	}
}

// ONLINE también llega por vdev_statechange (al terminar un resilver, al
// reconectar un disco) y NO debe alertar.
func TestDispatchVdevStateChangeOnlineIsQuiet(t *testing.T) {
	c, al, ctx := setupEventsAlerter(t)
	dispatchBlock(c, ctx, `Aug 11 2025 16:45:00.123456789 sysevent.fs.zfs.vdev_statechange
        class = "sysevent.fs.zfs.vdev_statechange"
        pool = "tank"
        vdev = "/dev/sdc1"
        vdev_state = "ONLINE"
`)
	list, err := al.List(ctx, 10)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("vdev ONLINE generó %d alertas: %+v", len(list), list)
	}
}
