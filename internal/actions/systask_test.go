// systask_test.go — el camino completo de SysTaskSetSchedule/SysTaskMigrate
// con un helper falso: que la comprobación de identidad esté REALMENTE delante
// de la escritura, no solo escrita en el paquete (#289).
package actions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzfs/internal/model"
)

const cronFileFixture = `# tareas de ZFS
PATH=/usr/local/sbin:/usr/bin
0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh --target /mnt/backup
`

// sysTaskFixture — servicio con un easyzfs-sysd falso que anota sus argumentos,
// y un árbol /etc temporal (EASYZFS_SYSD_ROOT) con /etc/cron.d/zfs-tasks.
// Devuelve el servicio y la ruta del log del helper.
func sysTaskFixture(t *testing.T, contenido string) (*Service, string) {
	t.Helper()
	svc, _ := newTestService(t)
	dir := t.TempDir()
	log := filepath.Join(dir, "sysd-args.log")

	helper := filepath.Join(dir, "easyzfs-sysd")
	body := "#!/bin/sh\necho \"$@\" >> " + log + "\nexit 0\n"
	if err := os.WriteFile(helper, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(root, "etc/cron.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "etc/cron.d/zfs-tasks"), []byte(contenido), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EASYZFS_SYSD_HELPER", helper)
	t.Setenv("EASYZFS_SYSD_ROOT", root)
	return svc, log
}

// tareaScrub — lo que el colector publicó: línea 3 del fichero.
func tareaScrub() model.SysTimer {
	return model.SysTimer{
		Source: "cron", Name: "zpool", Origin: "/etc/cron.d/zfs-tasks",
		Line: 3, Command: "/usr/sbin/zpool scrub TheZBox", Editable: true,
	}
}

func TestSysTaskSetScheduleLlamaAlHelper(t *testing.T) {
	svc, log := sysTaskFixture(t, cronFileFixture)
	if err := svc.SysTaskSetSchedule(context.Background(), "tester", tareaScrub(), "0 5 15 * *"); err != nil {
		t.Fatalf("SysTaskSetSchedule: %v", err)
	}
	out, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("el helper falso no fue invocado: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "cron-set /etc/cron.d/zfs-tasks 3 0 5 15 * *" {
		t.Errorf("args del helper = %q", got)
	}
}

// Lo que no puede volver a pasar: alguien inserta una línea por encima mientras
// el usuario tiene el formulario abierto, la línea 3 pasa a ser otro trabajo y
// el helper reescribe el horario de ESE. Aquí no se le puede ni llamar.
func TestSysTaskSetScheduleNoEscribeSiLaLineaCambio(t *testing.T) {
	const conLineaNueva = `# tareas de ZFS
PATH=/usr/local/sbin:/usr/bin
0 6 * * * root /usr/local/bin/otra-cosa.sh
0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh --target /mnt/backup
`
	svc, log := sysTaskFixture(t, conLineaNueva)
	err := svc.SysTaskSetSchedule(context.Background(), "tester", tareaScrub(), "0 5 15 * *")
	if !errors.Is(err, ErrSysTaskStale) {
		t.Fatalf("err=%v, quería ErrSysTaskStale", err)
	}
	if _, err := os.Stat(log); err == nil {
		b, _ := os.ReadFile(log)
		t.Errorf("se llamó al helper pese al desajuste: %q", strings.TrimSpace(string(b)))
	}
}

// La migración a systemd timer comparte objetivo y comparte la guarda.
func TestSysTaskMigrateNoEscribeSiLaLineaCambio(t *testing.T) {
	svc, log := sysTaskFixture(t, "# tareas\n# 0 3 1 * * root /usr/sbin/zpool scrub TheZBox\n0 9 * * * root /bin/true\n")
	err := svc.SysTaskMigrate(context.Background(), "tester", tareaScrub(), "scrub-mensual")
	if !errors.Is(err, ErrSysTaskStale) {
		t.Fatalf("err=%v, quería ErrSysTaskStale", err)
	}
	if _, err := os.Stat(log); err == nil {
		b, _ := os.ReadFile(log)
		t.Errorf("se llamó al helper pese al desajuste: %q", strings.TrimSpace(string(b)))
	}
}

// Y lo que cron sí entiende tiene que llegar al helper tal cual, sin que la
// validación nueva se lleve por delante horarios que funcionaban: nombres de
// día, rangos y pasos son sintaxis legítima y frecuente en un crontab real.
func TestSysTaskSetScheduleDejaPasarLaSintaxisBuena(t *testing.T) {
	for _, sched := range []string{"0 3 * * mon-fri", "0 3 * * sun,2-4", "*/15 * * * *", "0 3 31 feb *", "@weekly", "*/60 3 * * *"} {
		t.Run(sched, func(t *testing.T) {
			svc, log := sysTaskFixture(t, cronFileFixture)
			if err := svc.SysTaskSetSchedule(context.Background(), "tester", tareaScrub(), sched); err != nil {
				t.Fatalf("rechaza %q, que cron acepta: %v", sched, err)
			}
			out, err := os.ReadFile(log)
			if err != nil {
				t.Fatalf("no se llamó al helper: %v", err)
			}
			if got := strings.TrimSpace(string(out)); !strings.HasSuffix(got, sched) {
				t.Errorf("el helper recibió %q, esperaba que terminara en %q", got, sched)
			}
		})
	}
}

// El error que vuelve tiene que decir QUÉ campo está mal: la interfaz enseña el
// mensaje del servidor tal cual (errorMessage → e.message), y ante cinco campos
// un "entrada inválida" a secas deja al administrador buscando a ciegas.
func TestSysTaskSetScheduleDiceQueCampoFalla(t *testing.T) {
	svc, _ := sysTaskFixture(t, cronFileFixture)
	err := svc.SysTaskSetSchedule(context.Background(), "tester", tareaScrub(), "0 25 * * *")
	if err == nil {
		t.Fatal("acepta la hora 25")
	}
	if !errors.Is(err, ErrInvalidInput) {
		t.Errorf("no es ErrInvalidInput, la API no respondería 400: %v", err)
	}
	for _, quiero := range []string{"hora", "25"} {
		if !strings.Contains(err.Error(), quiero) {
			t.Errorf("el mensaje no menciona %q: %v", quiero, err)
		}
	}
}

func TestSysTaskMigrateLlamaAlHelper(t *testing.T) {
	svc, log := sysTaskFixture(t, cronFileFixture)
	if err := svc.SysTaskMigrate(context.Background(), "tester", tareaScrub(), "scrub-mensual"); err != nil {
		t.Fatalf("SysTaskMigrate: %v", err)
	}
	out, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("el helper falso no fue invocado: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "cron-to-timer /etc/cron.d/zfs-tasks 3 scrub-mensual" {
		t.Errorf("args del helper = %q", got)
	}
}

// Las guardas que ya había siguen delante de todo: nada fuera de /etc, ni
// horarios con sorpresas, ni nombres de unidad arbitrarios.
func TestSysTaskSetScheduleGuardas(t *testing.T) {
	casos := map[string]struct {
		task     model.SysTimer
		schedule string
		quiero   error
	}{
		"origen fuera de /etc": {model.SysTimer{Source: "cron", Origin: "/tmp/cron.d/x", Line: 1, Command: "/bin/true"}, "0 5 15 * *", ErrInvalidInput},
		"linea 0":              {model.SysTimer{Source: "cron", Origin: "/etc/cron.d/zfs-tasks", Line: 0, Command: "/bin/true"}, "0 5 15 * *", ErrInvalidInput},
		"schedule invalido":    {tareaScrub(), "0 5 15 *", ErrInvalidInput},
		"schedule con shell":   {tareaScrub(), "0 5 15 * *; rm -rf /", ErrInvalidInput},
		// Lo que la clase de caracteres dejaba pasar: cron descarta la entrada
		// y la tarea editada deja de ejecutarse sin decir nada (#305).
		"hora 25":          {tareaScrub(), "0 25 * * *", ErrInvalidInput},
		"minuto 60":        {tareaScrub(), "60 3 * * *", ErrInvalidInput},
		"dia del mes 32":   {tareaScrub(), "0 3 32 * *", ErrInvalidInput},
		"dia de semana 8":  {tareaScrub(), "0 3 * * 8", ErrInvalidInput},
		"nombre que no es": {tareaScrub(), "0 3 * * lunes", ErrInvalidInput},
		"rango invertido":  {tareaScrub(), "0 3 * * fri-2", ErrInvalidInput},
		"paso cero":        {tareaScrub(), "*/0 3 * * *", ErrInvalidInput},
		"cinco palabras":   {tareaScrub(), "abc def ghi jkl mno", ErrInvalidInput},
	}
	for nombre, c := range casos {
		t.Run(nombre, func(t *testing.T) {
			svc, log := sysTaskFixture(t, cronFileFixture)
			if err := svc.SysTaskSetSchedule(context.Background(), "tester", c.task, c.schedule); !errors.Is(err, c.quiero) {
				t.Fatalf("err=%v, quería %v", err, c.quiero)
			}
			if _, err := os.Stat(log); err == nil {
				t.Error("se llamó al helper pese al rechazo")
			}
		})
	}
}
