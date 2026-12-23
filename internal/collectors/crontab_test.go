// crontab_test.go — parseo de crontab. No había ninguno, y de aquí sale el
// número de línea con el que luego se REESCRIBE el fichero como root, así que
// conviene fijar el comportamiento antes de tocarlo (#289).
package collectors

import "testing"

// Un /etc/cron.d real: cabecera, PATH, entradas con usuario, un atajo y una
// línea de un paquete. Lo que importa es que el número de línea apunte a la
// línea de verdad, contando comentarios y asignaciones.
const cronDFixture = `# /etc/cron.d/zfs-tasks — tareas de ZFS
PATH=/usr/local/sbin:/usr/local/bin:/sbin:/bin:/usr/sbin:/usr/bin
MAILTO=root

0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh --target /mnt/backup
@daily root /usr/local/bin/zfs-report.sh
*/15 * * * * nacho /home/nacho/bin/check.sh
`

func TestParseCrontabNumeroDeLinea(t *testing.T) {
	got := parseCrontab(cronDFixture, "/etc/cron.d/zfs-tasks", true)
	if len(got) != 4 {
		t.Fatalf("%d tareas, quería 4: %+v", len(got), got)
	}
	quiero := []struct {
		line     int
		schedule string
		command  string
	}{
		{5, "0 3 1 * *", "/usr/sbin/zpool scrub TheZBox"},
		{6, "30 4 * * 0", "/usr/local/bin/zfs-backup.sh --target /mnt/backup"},
		{7, "@daily", "/usr/local/bin/zfs-report.sh"},
		{8, "*/15 * * * *", "/home/nacho/bin/check.sh"},
	}
	for i, q := range quiero {
		if got[i].Line != q.line {
			t.Errorf("tarea %d en línea %d, quería %d", i, got[i].Line, q.line)
		}
		if got[i].Schedule != q.schedule {
			t.Errorf("tarea %d schedule %q, quería %q", i, got[i].Schedule, q.schedule)
		}
		if got[i].Command != q.command {
			t.Errorf("tarea %d command %q, quería %q", i, got[i].Command, q.command)
		}
		if !got[i].Editable {
			t.Errorf("tarea %d no editable y viene de /etc/", i)
		}
	}
}

// El crontab de un usuario no lleva campo de usuario: el primer token tras el
// horario ya es el comando.
func TestParseCrontabSinCampoDeUsuario(t *testing.T) {
	got := parseCrontab("0 2 * * * /usr/local/bin/snap.sh --keep 7\n", "crontab", false)
	if len(got) != 1 {
		t.Fatalf("%d tareas, quería 1", len(got))
	}
	if got[0].Command != "/usr/local/bin/snap.sh --keep 7" {
		t.Errorf("command %q", got[0].Command)
	}
	if got[0].Editable {
		t.Error("el crontab de usuario no se edita por fichero, no debería ser editable")
	}
}

// Lo que NO es una tarea no puede ocupar un hueco en la lista, porque entonces
// el número de línea que se manda al helper apuntaría a otra cosa.
func TestParseCrontabDescartaLoQueNoEsTarea(t *testing.T) {
	const entrada = `# comentario
SHELL=/bin/bash
VAR=valor con espacios
   
0 3 * * *
@reboot
0 3 * * * root /bin/ok
`
	got := parseCrontab(entrada, "/etc/cron.d/x", true)
	if len(got) != 1 {
		t.Fatalf("%d tareas, quería 1 (solo la última): %+v", len(got), got)
	}
	if got[0].Line != 7 {
		t.Errorf("línea %d, quería 7", got[0].Line)
	}
	if got[0].Command != "/bin/ok" {
		t.Errorf("command %q", got[0].Command)
	}
}

// Una línea sin salto final sigue siendo una tarea y se numera igual. El helper
// la contaba de otra manera y no dejaba editarla (#289).
func TestParseCrontabUltimaLineaSinSaltoFinal(t *testing.T) {
	got := parseCrontab("# cabecera\n0 3 1 * * root /usr/sbin/zpool scrub tank", "/etc/cron.d/x", true)
	if len(got) != 1 {
		t.Fatalf("%d tareas, quería 1", len(got))
	}
	if got[0].Line != 2 {
		t.Errorf("línea %d, quería 2", got[0].Line)
	}
}
