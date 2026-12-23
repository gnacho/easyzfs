// Comprueba deploy/easyzfs-sysd, el helper root que edita /etc/cron* y
// /etc/systemd. No había ninguna prueba de sus efectos sobre el disco, que es
// lo único que hace, y por ahí se colaron dos fallos: dejaba en /etc/cron.d una
// copia del crontab que cronie vuelve a ejecutar (#288) y contaba las líneas
// con `wc -l`, que esconde la última línea de un fichero sin salto final (#289).
//
// Se ejecuta de verdad, con EASYZFS_SYSD_ROOT apuntando a un árbol temporal, y
// sin root: las operaciones de systemctl son no-op en ese modo.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sysdFixture — árbol /etc temporal con un /etc/cron.d/<name> de contenido dado.
// Devuelve la raíz.
func sysdFixture(t *testing.T, name, content string) string {
	t.Helper()
	raiz := t.TempDir()
	for _, d := range []string{"etc/cron.d", "etc/systemd/system"} {
		if err := os.MkdirAll(filepath.Join(raiz, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(raiz, "etc/cron.d", name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return raiz
}

// sysd — ejecuta el helper contra la raíz de prueba.
func sysd(t *testing.T, raiz string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"easyzfs-sysd"}, args...)...)
	cmd.Env = append(os.Environ(), "EASYZFS_SYSD_ROOT="+raiz)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// ficheros — nombres presentes en un directorio de la raíz de prueba.
func ficheros(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

const cronD = `# scrub mensual
0 3 1 * * root /usr/sbin/zpool scrub TheZBox
30 4 * * 0 root /usr/local/bin/zfs-backup.sh
`

// Lo que no puede volver a pasar: tras editar, /etc/cron.d tiene que contener
// exactamente lo que contenía. Cualquier fichero de más ahí es un crontab que
// cronie ejecuta, y al llevar el contenido ENTERO duplica también las entradas
// que el usuario no tocó.
func TestCronSetNoDejaNadaEnCronD(t *testing.T) {
	raiz := sysdFixture(t, "zfs-tasks", cronD)
	dir := filepath.Join(raiz, "etc/cron.d")
	antes := ficheros(t, dir)

	out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 * *")
	if err != nil {
		t.Fatalf("cron-set: %v\n%s", err, out)
	}

	despues := ficheros(t, dir)
	if strings.Join(antes, ",") != strings.Join(despues, ",") {
		t.Errorf("/etc/cron.d pasó de %v a %v: lo que sobra lo ejecuta cronie", antes, despues)
	}
	// Y el cambio sí se ha hecho.
	data, err := os.ReadFile(filepath.Join(dir, "zfs-tasks"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "0 5 15 * * root /usr/sbin/zpool scrub TheZBox") {
		t.Errorf("no se aplicó el horario nuevo:\n%s", data)
	}
	if !strings.Contains(string(data), "30 4 * * 0 root /usr/local/bin/zfs-backup.sh") {
		t.Errorf("se perdió una línea que no se tocaba:\n%s", data)
	}
}

// El backup sigue existiendo, solo que donde no se ejecuta.
func TestCronSetGuardaBackupFueraDeEtc(t *testing.T) {
	raiz := sysdFixture(t, "zfs-tasks", cronD)
	if out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 * *"); err != nil {
		t.Fatalf("cron-set: %v\n%s", err, out)
	}
	baks := ficheros(t, filepath.Join(raiz, "var/lib/easyzfs/cron-backups"))
	if len(baks) != 1 {
		t.Fatalf("%d backups, quería 1: %v", len(baks), baks)
	}
	data, err := os.ReadFile(filepath.Join(raiz, "var/lib/easyzfs/cron-backups", baks[0]))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != cronD {
		t.Errorf("el backup no es el original:\n%s", data)
	}
}

// La migración a systemd timer tenía el mismo problema, y peor: dejaba la línea
// comentada en el fichero y viva en la copia, así que el trabajo salía por cron
// y por el timer nuevo a la vez.
func TestCronToTimerNoDejaNadaEnCronD(t *testing.T) {
	raiz := sysdFixture(t, "zfs-scrub", "0 3 1 * * root /usr/sbin/zpool scrub TheZBox\n")
	dir := filepath.Join(raiz, "etc/cron.d")
	antes := ficheros(t, dir)

	out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/zfs-scrub", "1", "scrub-mensual")
	if err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	if despues := ficheros(t, dir); strings.Join(antes, ",") != strings.Join(despues, ",") {
		t.Errorf("/etc/cron.d pasó de %v a %v: el trabajo migrado seguiría saliendo por cron", antes, despues)
	}
	data, err := os.ReadFile(filepath.Join(dir, "zfs-scrub"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(data)), "#") {
		t.Errorf("la línea migrada no quedó comentada:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(raiz, "etc/systemd/system/easyzfs-scrub-mensual.timer")); err != nil {
		t.Errorf("no se creó el timer: %v", err)
	}
}

// Un fichero sin salto de línea final: su última entrada se lista como editable
// y tiene que poder editarse. `wc -l` decía que esa línea no existía.
func TestCronSetUltimaLineaSinSaltoFinal(t *testing.T) {
	raiz := sysdFixture(t, "sin-salto", "# cabecera\n0 3 1 * * root /usr/sbin/zpool scrub tank")
	out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/sin-salto", "2", "0 5 15 * *")
	if err != nil {
		t.Fatalf("cron-set rechazó la última línea: %v\n%s", err, out)
	}
	data, err := os.ReadFile(filepath.Join(raiz, "etc/cron.d", "sin-salto"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "0 5 15 * * root /usr/sbin/zpool scrub tank") {
		t.Errorf("no se aplicó el horario nuevo:\n%s", data)
	}
}

// Las guardas que ya había siguen cerradas: fuera de rango de verdad,
// comentarios, asignaciones de entorno y ficheros fuera de la whitelist.
func TestCronSetGuardas(t *testing.T) {
	casos := map[string][]string{
		"fuera de rango":        {"cron-set", "/etc/cron.d/zfs-tasks", "99", "0 5 15 * *"},
		"comentario":            {"cron-set", "/etc/cron.d/zfs-tasks", "1", "0 5 15 * *"},
		"fichero no permitido":  {"cron-set", "/etc/passwd", "1", "0 5 15 * *"},
		"schedule invalido":     {"cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 *"},
		"caracteres raros":      {"cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 * *; rm -rf /"},
		"linea no numerica":     {"cron-set", "/etc/cron.d/zfs-tasks", "2a", "0 5 15 * *"},
		"operacion desconocida": {"destroy-everything", "/etc/cron.d/zfs-tasks"},
		// #380: grep -qE va línea a línea; con un salto de línea aprobaba.
		"salto de linea final": {"cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 * *\n"},
		"retorno de carro":     {"cron-set", "/etc/cron.d/zfs-tasks", "2", "0 5 15 * *\r"},
		"nombre con salto":     {"cron-to-timer", "/etc/cron.d/zfs-tasks", "2", "scrub\n"},
	}
	for nombre, args := range casos {
		t.Run(nombre, func(t *testing.T) {
			raiz := sysdFixture(t, "zfs-tasks", cronD)
			out, err := sysd(t, raiz, args...)
			if err == nil {
				t.Fatalf("aceptado, esperaba rechazo:\n%s", out)
			}
			data, rerr := os.ReadFile(filepath.Join(raiz, "etc/cron.d", "zfs-tasks"))
			if rerr != nil {
				t.Fatal(rerr)
			}
			if string(data) != cronD {
				t.Errorf("el fichero cambió pese al rechazo:\n%s", data)
			}
		})
	}
}

// Una asignación de entorno no es una tarea y no se puede reescribir como tal.
func TestCronSetRechazaAsignacionDeEntorno(t *testing.T) {
	raiz := sysdFixture(t, "con-env", "PATH=/usr/bin:/bin\n0 3 1 * * root /bin/true\n")
	out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/con-env", "1", "0 5 15 * *")
	if err == nil {
		t.Fatalf("aceptó reescribir PATH=:\n%s", out)
	}
}

// El modo del fichero editado no lo decide este helper. Fijaba 0644 en todo lo
// que escribía, que es lo correcto para las unidades que crea de cero pero no
// para un /etc/cron.d que alguien dejó a 0600 a propósito (#295).
func TestCronSetConservaElModoDelFichero(t *testing.T) {
	for nombre, modo := range map[string]os.FileMode{"0600": 0o600, "0640": 0o640, "0644": 0o644} {
		t.Run(nombre, func(t *testing.T) {
			raiz := sysdFixture(t, "modo", cronD)
			f := filepath.Join(raiz, "etc/cron.d", "modo")
			if err := os.Chmod(f, modo); err != nil {
				t.Fatal(err)
			}
			if out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/modo", "2", "0 5 15 * *"); err != nil {
				t.Fatalf("cron-set: %v\n%s", err, out)
			}
			st, err := os.Stat(f)
			if err != nil {
				t.Fatal(err)
			}
			if got := st.Mode().Perm(); got != modo {
				t.Errorf("modo %04o tras editar, quería %04o", got, modo)
			}
		})
	}
}

// Una unidad nueva no tiene modo que conservar: 0644, como cualquier unit.
func TestCronToTimerCreaLaUnidadA0644(t *testing.T) {
	raiz := sysdFixture(t, "nueva", "0 3 1 * * root /usr/sbin/zpool scrub tank\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/nueva", "1", "nueva"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	for _, u := range []string{"easyzfs-nueva.timer", "easyzfs-nueva.service"} {
		st, err := os.Stat(filepath.Join(raiz, "etc/systemd/system", u))
		if err != nil {
			t.Fatal(err)
		}
		if got := st.Mode().Perm(); got != 0o644 {
			t.Errorf("%s con modo %04o, quería 0644", u, got)
		}
	}
}

// #380: ni unidades ni directorios de override con un salto de línea en el
// nombre. Antes se creaban 'easyzfs-scrub\n.timer' y 'x.timer\n.d/'.
func TestSysdNoCreaUnidadesConSaltoDeLinea(t *testing.T) {
	casos := map[string][]string{
		"cron-to-timer": {"cron-to-timer", "/etc/cron.d/zfs-tasks", "2", "scrub\n"},
		"timer-set":     {"timer-set", "x.timer\n", "daily"},
		"calendario":    {"timer-set", "x.timer", "daily\nUnit=otra.service"},
	}
	for nombre, args := range casos {
		t.Run(nombre, func(t *testing.T) {
			raiz := sysdFixture(t, "zfs-tasks", cronD)
			if out, err := sysd(t, raiz, args...); err == nil {
				t.Errorf("aceptado, esperaba rechazo:\n%s", out)
			}
			if got := ficheros(t, filepath.Join(raiz, "etc/systemd/system")); len(got) != 0 {
				t.Errorf("creó %q en /etc/systemd/system", got)
			}
		})
	}
}

// #411: cron-set conserva el comando byte a byte. Con 'awk -v' el '\%' de
// cron se convertía en '%' (salto de línea en un crontab) y el comando quedaba
// cortado en 'if [ $(date +'.
func TestCronSetConservaLasBarras(t *testing.T) {
	cmd := `root if [ $(date +\%w) -eq 0 ]; then printf 'a\\tb\n' >/dev/null; fi`
	raiz := sysdFixture(t, "zfsutils-linux", "# trim\n24 0 1-7 * * "+cmd+"\n")
	if out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/zfsutils-linux", "2", "24 0 8-14 * *"); err != nil {
		t.Fatalf("cron-set: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(raiz, "etc/cron.d/zfsutils-linux"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "# trim\n24 0 8-14 * * " + cmd + "\n"; string(got) != want {
		t.Errorf("línea reescrita mal:\n got %q\nwant %q", got, want)
	}
}
