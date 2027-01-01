package deploy

import (
	"path/filepath"
	"strings"
	"testing"
)

// En un crontab los campos se separan con cualquier mezcla de espacios y
// tabuladores. La migración cortaba por UN espacio: usuario y comando salían
// desplazados, la línea original quedaba comentada y el helper decía que bien.
func TestCronToTimerSeparaPorCualquierBlanco(t *testing.T) {
	casos := []struct{ nombre, linea, usuario, comando string }{
		{"tabuladores", "17 3\t* * 0\troot\t/usr/sbin/zpool scrub tank", "", "/usr/sbin/zpool scrub tank"},
		{"espacios dobles", "0  3 * * 0 root  /usr/sbin/zpool scrub tank", "", "/usr/sbin/zpool scrub tank"},
		{"otro usuario", "0 3 * * 0\tbackup\t/opt/b.sh  'a  b'\tc", "backup", "/opt/b.sh  'a  b'\tc"},
		{"atajo", "@daily\troot\t/opt/b.sh", "", "/opt/b.sh"},
		{"un espacio", "0 3 * * 0 root /opt/b.sh \\\\x", "", "/opt/b.sh \\\\x"},
	}
	for _, c := range casos {
		t.Run(c.nombre, func(t *testing.T) {
			raiz := sysdFixture(t, "tarea", c.linea+"\n")
			if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/tarea", "1", "prueba"); err != nil {
				t.Fatalf("cron-to-timer: %v\n%s", err, out)
			}
			script := leer(t, raiz, "var/lib/easyzfs/cron-migrated/easyzfs-prueba.sh")
			lineas := strings.Split(strings.TrimSuffix(script, "\n"), "\n")
			if got := lineas[len(lineas)-1]; got != c.comando {
				t.Errorf("comando %q, esperaba %q", got, c.comando)
			}
			usuario := ""
			for _, l := range strings.Split(leer(t, raiz, filepath.Join("etc/systemd/system", "easyzfs-prueba.service")), "\n") {
				if v, ok := strings.CutPrefix(l, "User="); ok {
					usuario = v
				}
			}
			if usuario != c.usuario {
				t.Errorf("User=%q, esperaba %q", usuario, c.usuario)
			}
		})
	}
}

// Una línea sin comando no se migra.
func TestCronToTimerSinComandoNoMigra(t *testing.T) {
	raiz := sysdFixture(t, "tarea", "0 3 * * 0\t/opt/b.sh\n")
	if out, err := sysd(t, raiz, "cron-to-timer", "/etc/cron.d/tarea", "1", "prueba"); err == nil {
		t.Fatalf("debería rechazarla:\n%s", out)
	}
	if got := leer(t, raiz, "etc/cron.d/tarea"); got != "0 3 * * 0\t/opt/b.sh\n" {
		t.Errorf("la línea original ha cambiado: %q", got)
	}
}
