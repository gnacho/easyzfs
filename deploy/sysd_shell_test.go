// sysd_shell_test.go — lo que de verdad ejecuta la unidad migrada. cron corre
// el comando con un shell y systemd no: ExecStart= se trocea en palabras y se
// ejecuta directamente, así que una redirección copiada tal cual se convierte en
// dos argumentos (#301). Los tests ejecutan el ExecStart generado de la misma
// manera que lo haría systemd, en vez de conformarse con que el fichero exista.
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// execStartDe — el ExecStart= de la unidad de servicio generada.
func execStartDe(t *testing.T, raiz, unidad string) string {
	t.Helper()
	for _, l := range strings.Split(leer(t, raiz, "etc/systemd/system/"+unidad), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "ExecStart="); ok {
			return v
		}
	}
	t.Fatalf("%s no tiene ExecStart=", unidad)
	return ""
}

// comoSystemd — ejecuta un ExecStart igual que systemd: la cadena se parte en
// palabras y se ejecuta el primer elemento con el resto como argumentos. NO hay
// shell, que es justo lo que se olvidaba. Medido con una unidad de usuario real:
//
//	ExecStart=/usr/bin/printf '[%%s]\n' hola > /tmp/opencode/redir.txt
//	  → [>]
//	  → [/tmp/opencode/redir.txt]   (y el fichero no se creó)
func comoSystemd(t *testing.T, execStart string) (string, error) {
	t.Helper()
	campos := strings.Fields(execStart)
	if len(campos) == 0 {
		t.Fatal("ExecStart vacío")
	}
	out, err := exec.Command(campos[0], campos[1:]...).CombinedOutput()
	return string(out), err
}

// Lo que no puede volver a pasar: una redirección, que es lo más corriente que
// hay en un crontab, tiene que seguir redirigiendo después de migrar.
func TestMigradoRedirigeDeVerdad(t *testing.T) {
	dir := t.TempDir()
	salida := filepath.Join(dir, "salida.txt")
	raiz := sysdFixture(t, "redir", "0 3 * * * root /usr/bin/printf hola > "+salida+"\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/redir", "1", "redir"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	if out, err := comoSystemd(t, execStartDe(t, raiz, "easyzfs-redir.service")); err != nil {
		t.Fatalf("la unidad migrada falló: %v\n%s", err, out)
	}
	data, err := os.ReadFile(salida)
	if err != nil {
		t.Fatalf("no se redirigió nada al fichero: %v", err)
	}
	if string(data) != "hola" {
		t.Errorf("el fichero contiene %q, quería %q", string(data), "hola")
	}
}

// Lo mismo con los operadores: `&&`, `|` y `;` son shell, y sin shell son
// argumentos del primer programa de la línea.
func TestMigradoEjecutaOperadoresDeShell(t *testing.T) {
	dir := t.TempDir()
	testigo := filepath.Join(dir, "segundo.txt")
	linea := "0 3 * * * root /usr/bin/true && /usr/bin/touch " + testigo + "\n"
	raiz := sysdFixture(t, "ops", linea)
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/ops", "1", "ops"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	if out, err := comoSystemd(t, execStartDe(t, raiz, "easyzfs-ops.service")); err != nil {
		t.Fatalf("la unidad migrada falló: %v\n%s", err, out)
	}
	if _, err := os.Stat(testigo); err != nil {
		t.Errorf("no se ejecutó la segunda mitad de '&&': %v", err)
	}
}

// Y la sustitución de comandos, que es lo que usa cualquier línea que mete la
// fecha en el nombre de un snapshot.
func TestMigradoHaceSustitucionDeComandos(t *testing.T) {
	raiz := sysdFixture(t, "subst", "0 3 * * * root /usr/bin/echo snap-$(/usr/bin/echo 2026)\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/subst", "1", "subst"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	out, err := comoSystemd(t, execStartDe(t, raiz, "easyzfs-subst.service"))
	if err != nil {
		t.Fatalf("la unidad migrada falló: %v\n%s", err, out)
	}
	if strings.TrimSpace(out) != "snap-2026" {
		t.Errorf("imprimió %q, quería %q", strings.TrimSpace(out), "snap-2026")
	}
}

// En cron `\%` es un % literal y cron se come la barra invertida antes de
// pasarle la línea al shell, así que `date +\%Y` imprime el año. Doblando el %
// para systemd sin quitar la barra, el comando imprimía `\2026`.
func TestMigradoDesescapaElPorcientoDeCron(t *testing.T) {
	raiz := sysdFixture(t, "pct", `0 3 * * * root /usr/bin/date +\%Y`+"\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/pct", "1", "pct"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	out, err := comoSystemd(t, execStartDe(t, raiz, "easyzfs-pct.service"))
	if err != nil {
		t.Fatalf("la unidad migrada falló: %v\n%s", err, out)
	}
	got := strings.TrimSpace(out)
	if strings.Contains(got, `\`) || strings.Contains(got, "%") {
		t.Errorf("imprimió %q: la barra o el %% de cron llegaron al comando", got)
	}
	if len(got) != 4 {
		t.Errorf("imprimió %q, quería un año de cuatro cifras", got)
	}
}

// Un % SIN escapar no es parte del comando: en cron termina la orden y lo que
// sigue se le pasa por entrada estándar. Eso no tiene equivalente aquí, así que
// se rechaza antes de tocar nada, que es mejor que traducirlo mal.
func TestMigradoRechazaPorcientoSinEscapar(t *testing.T) {
	raiz := sysdFixture(t, "stdin", "0 3 * * * root /usr/bin/cat %primera linea%segunda\n")
	out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/stdin", "1", "stdin")
	if err == nil {
		t.Fatalf("aceptó un %% sin escapar:\n%s", out)
	}
	// Y no deja nada a medias.
	for _, rel := range []string{
		"etc/systemd/system/easyzfs-stdin.service",
		"etc/systemd/system/easyzfs-stdin.timer",
		"var/lib/easyzfs/cron-migrated/easyzfs-stdin.sh",
	} {
		if _, err := os.Stat(filepath.Join(raiz, rel)); err == nil {
			t.Errorf("creó %s pese a rechazar la línea", rel)
		}
	}
	if !strings.Contains(leer(t, raiz, "etc/cron.d/stdin"), "0 3 * * * root /usr/bin/cat") {
		t.Error("tocó el fichero de cron pese a rechazar la línea")
	}
}

// El script de una tarea que corre como root no lo lee nadie más: es una orden
// privilegiada que puede traer rutas o credenciales. Sin bit de ejecución,
// porque la unidad lo invoca como `sh script`.
func TestScriptMigradoRestringido(t *testing.T) {
	raiz := sysdFixture(t, "perm", "0 3 * * * root /usr/sbin/zpool scrub tank\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/perm", "1", "perm"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	script := filepath.Join(raiz, "var/lib/easyzfs/cron-migrated/easyzfs-perm.sh")
	st, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o600 {
		t.Errorf("script con modo %04o, quería 0600", got)
	}
	cuerpo := leer(t, raiz, "var/lib/easyzfs/cron-migrated/easyzfs-perm.sh")
	if !strings.Contains(cuerpo, "/usr/sbin/zpool scrub tank") {
		t.Errorf("el script no lleva el comando:\n%s", cuerpo)
	}
	if strings.Contains(cuerpo, "root /usr/sbin") {
		t.Errorf("el script se quedó el campo de usuario de cron:\n%s", cuerpo)
	}
}

// Y si la línea de cron trae otro usuario, la unidad lleva User= y systemd
// ejecuta el script COMO ese usuario: si no puede leerlo, la unidad falla con un
// permiso denegado en cada ejecución. En producción el script es de root, así
// que 0600 lo dejaría fuera; el directorio también tiene que poder atravesarse.
func TestScriptMigradoLegiblePorElUsuarioDelServicio(t *testing.T) {
	raiz := sysdFixture(t, "comouser", "0 3 * * * nobody /usr/local/bin/tarea.sh\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/comouser", "1", "comouser"); err != nil {
		t.Fatalf("cron-to-timer: %v\n%s", err, out)
	}
	if !strings.Contains(leer(t, raiz, "etc/systemd/system/easyzfs-comouser.service"), "User=nobody") {
		t.Fatal("la unidad no lleva User=nobody, el caso que se quiere probar")
	}
	script := filepath.Join(raiz, "var/lib/easyzfs/cron-migrated/easyzfs-comouser.sh")
	st, err := os.Stat(script)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got&0o044 == 0 {
		t.Errorf("script con modo %04o: User=nobody no podría leerlo", got)
	}
	if got := st.Mode().Perm(); got&0o022 != 0 {
		t.Errorf("script con modo %04o: escribible por quien no es su dueño", got)
	}
	dir, err := os.Stat(filepath.Dir(script))
	if err != nil {
		t.Fatal(err)
	}
	if got := dir.Mode().Perm(); got&0o011 == 0 {
		t.Errorf("directorio con modo %04o: no se puede atravesar para llegar al script", got)
	}
}
