// cron_test.go — el parser de líneas de crontab, compartido por el colector que
// lista las tareas y por la comprobación que precede a reescribirlas (#289).
// Los dos tienen que leer una línea exactamente igual o la comprobación no vale.
package model

import "testing"

func TestParseCronLineSistema(t *testing.T) {
	casos := []struct {
		line     string
		schedule string
		command  string
	}{
		{"0 3 1 * * root /usr/sbin/zpool scrub TheZBox", "0 3 1 * *", "/usr/sbin/zpool scrub TheZBox"},
		{"*/15 * * * * nacho /home/nacho/bin/check.sh --quiet", "*/15 * * * *", "/home/nacho/bin/check.sh --quiet"},
		{"0 2 * * 1-5 root /bin/sh -c 'echo hola'", "0 2 * * 1-5", "/bin/sh -c 'echo hola'"},
		// Espacios y tabuladores de más: el colector normaliza con Fields, así
		// que la comprobación tiene que normalizar igual.
		{"0\t3\t1\t*\t*\troot\t/usr/sbin/zpool  scrub   TheZBox", "0 3 1 * *", "/usr/sbin/zpool scrub TheZBox"},
		{"   0 3 1 * * root /bin/true   ", "0 3 1 * *", "/bin/true"},
		{"@daily root /usr/local/bin/zfs-report.sh", "@daily", "/usr/local/bin/zfs-report.sh"},
		{"@reboot root /usr/local/bin/arranque.sh --now", "@reboot", "/usr/local/bin/arranque.sh --now"},
	}
	for _, c := range casos {
		sched, cmd, ok := ParseCronLine(c.line, true)
		if !ok {
			t.Errorf("%q descartada", c.line)
			continue
		}
		if sched != c.schedule || cmd != c.command {
			t.Errorf("%q → (%q, %q), quería (%q, %q)", c.line, sched, cmd, c.schedule, c.command)
		}
	}
}

// Sin campo de usuario (crontab de un usuario): el primer token tras el horario
// ya es el comando. La misma línea leída con hasUser distinto da comandos
// distintos, que es precisamente por lo que el parámetro existe.
func TestParseCronLineSinUsuario(t *testing.T) {
	const line = "0 3 1 * * /usr/sbin/zpool scrub TheZBox"
	if _, cmd, ok := ParseCronLine(line, false); !ok || cmd != "/usr/sbin/zpool scrub TheZBox" {
		t.Errorf("(%q, %v)", cmd, ok)
	}
	if _, cmd, ok := ParseCronLine(line, true); !ok || cmd != "scrub TheZBox" {
		t.Errorf("con usuario: (%q, %v)", cmd, ok)
	}
}

// Lo que no es una tarea tiene que quedar fuera: si colara, ocuparía un sitio
// en la lista y el número de línea que se manda a reescribir apuntaría a otra
// cosa.
func TestParseCronLineDescarta(t *testing.T) {
	for _, line := range []string{
		"",
		"   ",
		"\t",
		"# 0 3 1 * * root /bin/true",
		"   # comentado con sangría",
		"PATH=/usr/local/sbin:/usr/bin",
		"MAILTO=root",
		"SHELL=/bin/bash",
		"0 3 * * *",                    // sin comando
		"0 3 * * * root",               // usuario sin comando
		"@daily",                       // atajo pelado
		"0 3 1 * * /bin/true",          // en un fichero de sistema falta el usuario
		"VAR=valor con espacios y mas", // asignación con pinta de 5 campos
		// Asignación con bastantes palabras: llega a los 7 campos que exige un
		// fichero de sistema, así que el único filtro que la descarta es el "="
		// del primer campo. cron trata la línea entera como valor.
		"MAILTO=root admin otro mas y uno mas todavia",
		"CRON_TZ=Europe/Madrid esto no es un comando ni lo pretende",
	} {
		if sched, cmd, ok := ParseCronLine(line, true); ok {
			t.Errorf("%q aceptada como tarea → (%q, %q)", line, sched, cmd)
		}
	}
}

// Un atajo con un solo campo detrás: no se puede saber si es el usuario o el
// comando, y se toma como comando, que es lo que puede servir de algo.
func TestParseCronLineAtajoConUnSoloCampo(t *testing.T) {
	sched, cmd, ok := ParseCronLine("@daily /usr/local/bin/solo.sh", true)
	if !ok || sched != "@daily" || cmd != "/usr/local/bin/solo.sh" {
		t.Errorf("(%q, %q, %v)", sched, cmd, ok)
	}
}
