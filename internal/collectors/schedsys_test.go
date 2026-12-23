package collectors

import (
	"strings"
	"testing"

	"easyzfs/internal/model"
)

// La vista Tareas solo debe mostrar tareas del sistema relacionadas con ZFS:
// snapshots, scrubs y herramientas del ecosistema. Timers como logrotate,
// apt-daily, xfs_scrub_all o e2scrub_all NO son ZFS aunque digan "scrub".
func TestIsZFSTask(t *testing.T) {
	yes := []model.SysTimer{
		{Name: "zfs-auto-snapshot-daily.timer"},
		{Name: "sanoid.timer"},
		{Name: "sanoid-prune.service", Command: "sanoid --prune-snapshots"},
		{Name: "zrepl.service", Command: "/usr/bin/zrepl daemon"},
		{Name: "backup.timer", Command: "/usr/bin/syncoid tank/data backup/data"},
		{Name: "scrub-raid.timer", Command: "/usr/sbin/zpool scrub raid"},
		{Name: "snap.timer", Command: "/usr/sbin/zfs snapshot tank@daily"},
		{Name: "zed.service"},
		{Name: "cron", Schedule: "0 3 * * 0", Command: "zpool scrub tank", Origin: "/etc/cron.d/zfs"},
		{Name: "znapzend.service"},
	}
	no := []model.SysTimer{
		{Name: "logrotate.timer"},
		{Name: "apt-daily.timer"},
		{Name: "xfs_scrub_all.timer"}, // dice scrub pero es XFS
		{Name: "e2scrub_all.timer"},   // idem ext4
		{Name: "fstrim.timer"},
		{Name: "pve-daily-update.timer"},
		{Name: "man-db.timer"},
		{Name: "snap-photos.timer", Command: "rsync -a /photos /backup"}, // snapshot de ficheros, no ZFS
		{Name: ""},
	}
	for _, tt := range yes {
		if !isZFSTask(tt) {
			t.Errorf("%+v debería ser tarea ZFS", tt)
		}
	}
	for _, tt := range no {
		if isZFSTask(tt) {
			t.Errorf("%+v NO debería ser tarea ZFS", tt)
		}
	}
}

// El origen decide igual que el nombre y el comando: un fichero de cron con
// nombre de ZFS que llama a un script propio es el caso casero de verdad, y no
// dice "zfs" por ningún otro sitio. Las entradas salen del productor real
// (parseCrontab), no escritas a mano, para que los campos vayan emparejados como
// en producción (#310).
func TestIsZFSTaskPorElOrigen(t *testing.T) {
	casos := []struct {
		linea, origen string
		quiero        bool
	}{
		{"0 3 * * * root /root/scripts/snap.sh", "/etc/cron.d/zfs-backup", true},
		{"0 3 * * * root /usr/local/bin/backup.sh tank", "/etc/cron.d/zfs-snapshots", true},
		{"30 2 * * 0 root /opt/bin/scrub-semanal", "/etc/cron.d/sanoid-local", true},
		// Control: el origen manda, pero solo cuando dice algo de ZFS.
		{"0 3 * * * root /root/scripts/snap.sh", "/etc/cron.d/backups", false},
		{"0 * * * * root /usr/sbin/logrotate /etc/logrotate.conf", "/etc/cron.d/logrotate", false},
		{"@daily root /usr/bin/e2scrub_all", "/etc/cron.d/e2scrub_all", false},
	}
	for _, c := range casos {
		tareas := parseCrontab(c.linea, c.origen, true)
		if len(tareas) != 1 {
			t.Fatalf("%q en %s: parseCrontab devolvió %d tareas, el caso no mide nada",
				c.linea, c.origen, len(tareas))
		}
		tarea := tareas[0]
		// Si el nombre o el comando ya casan, el caso no prueba el origen.
		if c.quiero && (zfsTaskRe.MatchString(tarea.Name) || zfsTaskRe.MatchString(tarea.Command)) {
			t.Errorf("el caso %q (%s) casa por nombre %q o comando %q, así que no mide el origen",
				c.linea, c.origen, tarea.Name, tarea.Command)
			continue
		}
		if got := isZFSTask(tarea); got != c.quiero {
			t.Errorf("isZFSTask(name=%q cmd=%q origin=%q) = %v, esperaba %v",
				tarea.Name, tarea.Command, tarea.Origin, got, c.quiero)
		}
	}
}

// El horario NO decide: es una línea de cron o un OnCalendar y no puede
// contener nada del patrón, así que mirarlo era ocupar el sitio del origen con
// una comprobación que no caza nunca.
func TestElHorarioNoDecideSiUnaTareaEsZFS(t *testing.T) {
	for _, sched := range []string{"0 3 * * *", "@daily", "@weekly",
		"*-*-* 03:00:00", "Mon *-*-* 03:00:00", "*-*-01..07 15:00:00", "*-*-01,11,21 00:00:00"} {
		if zfsTaskRe.MatchString(sched) {
			t.Errorf("el horario %q casa con el patrón: la premisa de #310 ya no vale", sched)
		}
	}
	// Y aunque casara, no se mira.
	if isZFSTask(model.SysTimer{Name: "cosa.timer", Command: "/usr/bin/cosa", Schedule: "zfs"}) {
		t.Error("una tarea sin ZFS en nombre, comando ni origen se da por ZFS por el horario")
	}
}

// La propiedad de systemd es TimersCalendar, no OnCalendar. Las entradas son
// salida LITERAL de 'systemctl show -p TimersCalendar --value' en systemd 262
// (Arch) y 257 (Debian 13, el host de producción).
func TestParseTimersCalendar(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		{"diario", "{ OnCalendar=*-*-* 00:00:00 ; next_elapse=Wed 2026-12-23 00:00:00 CET }", "*-*-* 00:00:00"},
		{"con día de la semana", "{ OnCalendar=Mon *-*-* 00:00:00 ; next_elapse=Mon 2026-12-28 00:00:00 CET }", "Mon *-*-* 00:00:00"},
		{"lista de días del mes", "{ OnCalendar=*-*-01,11,21 00:00:00 ; next_elapse=Fri 2027-01-01 18:51:01 CET }", "*-*-01,11,21 00:00:00"},
		{"rango de días", "{ OnCalendar=Sat *-*-01..07 15:00:00 ; next_elapse=Sat 2027-01-02 15:00:00 CET }", "Sat *-*-01..07 15:00:00"},
		{"varias directivas", "{ OnCalendar=Mon *-*-* 03:00:00 ; next_elapse=Mon 2026-12-28 03:00:00 CET }\n{ OnCalendar=Thu *-*-* 03:00:00 ; next_elapse=Thu 2026-12-24 03:00:00 CET }",
			"Mon *-*-* 03:00:00, Thu *-*-* 03:00:00"},
		// Timer monotónico: TimersCalendar sale vacío y el spec vive en
		// TimersMonotonic, que esta app no sabe editar.
		{"monotónico", "", ""},
		{"solo salto de línea", "\n", ""},
		// Defensa: si algún día desapareciera el next_elapse.
		{"sin next_elapse", "{ OnCalendar=daily }", "daily"},
	}
	for _, tc := range cases {
		if got := parseTimersCalendar(tc.out); got != tc.want {
			t.Errorf("%s: parseTimersCalendar = %q, esperaba %q", tc.name, got, tc.want)
		}
	}
}

// Lo que el editor recibe tiene que ser lo que el editor sabe leer: un spec
// sacado de TimersCalendar debe encajar en 'systemd-analyze calendar'. Aquí no
// se puede invocar systemd, así que se comprueba lo que rompía antes: que el
// valor no arrastra el "{ " ni el "; next_elapse=…".
func TestParseTimersCalendarNoArrastraAdornos(t *testing.T) {
	got := parseTimersCalendar("{ OnCalendar=Mon *-*-* 00:00:00 ; next_elapse=Mon 2026-12-28 00:00:00 CET }")
	for _, bad := range []string{"{", "}", ";", "next_elapse"} {
		if strings.Contains(got, bad) {
			t.Errorf("el spec %q arrastra %q", got, bad)
		}
	}
}

// La propiedad va fijada: 'systemctl show -p <loquesea>' devuelve cadena
// vacía con estado 0 para cualquier nombre, existan o no, así que un error
// aquí no se manifiesta como fallo sino como una columna en blanco.
func TestTimerCalendarArgsUsesRealProperty(t *testing.T) {
	args := timerCalendarArgs("zfs-scrub-monthly@rpool.timer")
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "TimersCalendar") {
		t.Errorf("args=%v: TimersCalendar es la propiedad real; OnCalendar es la directiva del fichero de unidad", args)
	}
	if !strings.Contains(joined, "--value") {
		t.Errorf("args=%v: sin --value la salida vendría como 'TimersCalendar={...}'", args)
	}
	if args[len(args)-1] != "zfs-scrub-monthly@rpool.timer" {
		t.Errorf("args=%v: la unidad va al final", args)
	}
}

// Un timer monotónico no se puede editar desde aquí: el editor escribe
// OnCalendar y eso le SUMA un disparador en vez de sustituirlo.
func TestFillCalendarsMonotonicNoEditable(t *testing.T) {
	timers := []model.SysTimer{
		{Source: "systemd", Name: "zfs-scrub-monthly@rpool.timer", Editable: true},
		{Source: "systemd", Name: "zfs-cleanup.timer", Editable: true},
		{Source: "cron", Name: "zfs-auto-snapshot", Schedule: "0 * * * *", Editable: true},
	}
	fillCalendars(timers, func(unit string) string {
		if unit == "zfs-scrub-monthly@rpool.timer" {
			return "Sun *-*-* 02:00:00"
		}
		return "" // monotónico: TimersCalendar vacío
	})
	if timers[0].Schedule != "Sun *-*-* 02:00:00" || !timers[0].Editable {
		t.Errorf("timer de calendario = %+v, esperaba horario y editable", timers[0])
	}
	if timers[1].Editable {
		t.Error("un timer sin spec de calendario no debe ofrecerse como editable")
	}
	// El cron no se toca: su horario viene del fichero, no de systemctl.
	if timers[2].Schedule != "0 * * * *" || !timers[2].Editable {
		t.Errorf("cron = %+v, no debería tocarse", timers[2])
	}
}
