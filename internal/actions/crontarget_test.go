// crontarget_test.go — la comprobación que falta antes de reescribir una línea
// de cron como root (#289): que la línea siga siendo la tarea que el usuario
// tenía delante y no otra que haya ocupado su sitio.
package actions

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"easyzfs/internal/model"
)

const cronOriginal = `# tareas de ZFS
PATH=/usr/local/sbin:/usr/bin
0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh --target /mnt/backup
`

// tarea — lo que el colector habría publicado para la línea 3 del fichero.
func tarea(t *testing.T, contenido string, line int, command string) model.SysTimer {
	t.Helper()
	f := filepath.Join(t.TempDir(), "zfs-tasks")
	if err := os.WriteFile(f, []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	return model.SysTimer{Source: "cron", Origin: f, Line: line, Command: command, Editable: true}
}

func TestVerifyCronTargetCoincide(t *testing.T) {
	task := tarea(t, cronOriginal, 3, "/usr/sbin/zpool scrub TheZBox")
	if err := verifyCronTarget(task); err != nil {
		t.Fatalf("rechazó la línea correcta: %v", err)
	}
}

// El caso de verdad: alguien mete una línea por encima entre el momento en que
// el colector leyó el fichero y el momento en que se escribe. La línea 3 pasa a
// ser OTRO trabajo, y antes se reescribía su horario sin que nadie se enterara.
func TestVerifyCronTargetLineaDesplazada(t *testing.T) {
	const conLineaNueva = `# tareas de ZFS
PATH=/usr/local/sbin:/usr/bin
0 6 * * * root /usr/local/bin/otra-cosa.sh
0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh --target /mnt/backup
`
	task := tarea(t, conLineaNueva, 3, "/usr/sbin/zpool scrub TheZBox")
	err := verifyCronTarget(task)
	if !errors.Is(err, ErrSysTaskStale) {
		t.Fatalf("err=%v, quería ErrSysTaskStale: se habría reescrito otra-cosa.sh", err)
	}
}

// Variantes del mismo desajuste.
func TestVerifyCronTargetDesajustes(t *testing.T) {
	casos := map[string]struct {
		contenido string
		line      int
		command   string
	}{
		"la linea ya no existe":           {cronOriginal, 99, "/usr/sbin/zpool scrub TheZBox"},
		"ahora es un comentario":          {"# tareas\n# 0 3 1 * * root /usr/sbin/zpool scrub TheZBox\n", 2, "/usr/sbin/zpool scrub TheZBox"},
		"ahora es PATH=":                  {"# tareas\nPATH=/usr/bin\n", 2, "/usr/sbin/zpool scrub TheZBox"},
		"el comando cambió":               {cronOriginal, 3, "/usr/sbin/zpool scrub otro-pool"},
		"mismo comando, otros argumentos": {cronOriginal, 4, "/usr/local/bin/zfs-backup.sh"},
		"linea 0":                         {cronOriginal, 0, "/usr/sbin/zpool scrub TheZBox"},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			if err := verifyCronTarget(tarea(t, c.contenido, c.line, c.command)); !errors.Is(err, ErrSysTaskStale) {
				t.Errorf("err=%v, quería ErrSysTaskStale", err)
			}
		})
	}
}

// Fail-closed: si el fichero no se puede leer no se puede afirmar que la línea
// sea la correcta, y detrás viene una escritura en /etc como root.
func TestVerifyCronTargetFicheroIlegible(t *testing.T) {
	task := model.SysTimer{
		Source: "cron", Origin: filepath.Join(t.TempDir(), "no-existe"),
		Line: 3, Command: "/usr/sbin/zpool scrub TheZBox",
	}
	if err := verifyCronTarget(task); !errors.Is(err, ErrSysTaskStale) {
		t.Errorf("err=%v, quería ErrSysTaskStale", err)
	}
}

// La última línea sin salto final es una línea como cualquier otra: el colector
// la lista, así que la verificación tiene que encontrarla.
func TestVerifyCronTargetUltimaLineaSinSaltoFinal(t *testing.T) {
	task := tarea(t, "# cabecera\n0 3 1 * * root /usr/sbin/zpool scrub tank", 2, "/usr/sbin/zpool scrub tank")
	if err := verifyCronTarget(task); err != nil {
		t.Errorf("rechazó la última línea de un fichero sin salto final: %v", err)
	}
}
