// sysd_guards_test.go — las guardas de la escritura privilegiada: qué ficheros
// puede tocar el helper (#298) y qué llega a aparecer dentro de /etc/cron.d
// mientras los toca (#299). Son las dos cosas que el helper existe para
// garantizar, porque es la única parte que corre como root.
package deploy

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Lo que no puede volver a pasar: el filtro miraba el PREFIJO de la ruta y el
// basename, y ninguno de los dos ve un "..", así que /etc/cron.d/../passwd
// pasaba entero y el helper reescribía la primera línea de /etc/passwd.
func TestCronSetRechazaRutasFueraDeCronD(t *testing.T) {
	rutas := []string{
		"/etc/cron.d/../passwd",
		"/etc/cron.d/../../etc/passwd",
		"/etc/cron.d/sub/../../passwd",
		// Sin ".." y con el prefijo correcto, pero fuera del directorio: cron
		// no lee subdirectorios, así que tampoco es cosa del helper tocar ahí.
		"/etc/cron.d/sub/fichero",
	}
	for _, ruta := range rutas {
		t.Run(ruta, func(t *testing.T) {
			raiz := sysdFixture(t, "ok", cronD)
			victima := filepath.Join(raiz, "etc/passwd")
			// Dos líneas y se edita la SEGUNDA: la primera de cronD es un
			// comentario, y entonces el que paraba el caso era el filtro de
			// comentarios y no la guarda que se está probando.
			const original = "root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n"
			if err := os.WriteFile(victima, []byte(original), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(raiz, "etc/cron.d/sub"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(raiz, "etc/cron.d/sub/fichero"), []byte(cronD), 0o644); err != nil {
				t.Fatal(err)
			}
			out, err := sysd(t, raiz, "cron-set", ruta, "2", "0 5 15 * *")
			if err == nil {
				t.Errorf("aceptó %q:\n%s", ruta, out)
			}
			data, err := os.ReadFile(victima)
			if err != nil {
				t.Fatal(err)
			}
			if string(data) != original {
				t.Errorf("tocó /etc/passwd: %q", string(data))
			}
		})
	}
}

// Y el camino bueno sigue funcionando: la guarda nueva no puede cargarse la
// edición normal ni la de /etc/crontab, que está fuera de /etc/cron.d.
func TestCronSetSigueAceptandoLoLegitimo(t *testing.T) {
	raiz := sysdFixture(t, "ok", cronD)
	if out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/ok", "2", "0 5 15 * *"); err != nil {
		t.Fatalf("cron-set en /etc/cron.d: %v\n%s", err, out)
	}
	crontab := filepath.Join(raiz, "etc/crontab")
	if err := os.WriteFile(crontab, []byte(cronD), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := sysd(t, raiz, "cron-set", "/etc/crontab", "2", "0 6 15 * *"); err != nil {
		t.Fatalf("cron-set en /etc/crontab: %v\n%s", err, out)
	}
	if !strings.Contains(leer(t, raiz, "etc/crontab"), "0 6 15 * *") {
		t.Error("no escribió el horario nuevo en /etc/crontab")
	}
}

// cronLeeria — si cron cargaría un fichero con ese nombre. Es lo que hace
// not_a_crontab() en cronie/src/database.c: descarta lo que empieza por "." o
// "#", lo que acaba en "~" y los sufijos de RPM, y lo demás lo lee.
func cronLeeria(nombre string) bool {
	switch {
	case nombre == "." || nombre == "..":
		return false
	case strings.HasPrefix(nombre, "."), strings.HasPrefix(nombre, "#"):
		return false
	case strings.HasSuffix(nombre, "~"):
		return false
	case strings.HasSuffix(nombre, ".rpmsave"),
		strings.HasSuffix(nombre, ".rpmorig"),
		strings.HasSuffix(nombre, ".rpmnew"):
		return false
	}
	return true
}

// Lo que no puede volver a pasar: el temporal de la escritura atómica se
// llamaba "<fichero>.XXXXXX" y vivía en /etc/cron.d, o sea que durante la
// escritura había ahí un segundo crontab con el fichero ENTERO, en un
// directorio que cron vigila por inotify.
//
// Se mira el directorio en bucle mientras el helper trabaja. El fichero se hace
// grande a propósito: la ventana es lo que tarda el `cat`, y con una línea no
// da tiempo ni a verlo.
func TestCronSetNoPublicaUnSegundoCrontabMientrasEscribe(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(cronD)
	for i := 0; i < 20000; i++ {
		sb.WriteString("0 3 1 * * root /usr/local/bin/relleno.sh\n")
	}
	raiz := sysdFixture(t, "grande", sb.String())
	dir := filepath.Join(raiz, "etc/cron.d")

	var mu sync.Mutex
	vistos := map[string]bool{}
	parar := make(chan struct{})
	hecho := make(chan struct{})
	go func() {
		defer close(hecho)
		for {
			select {
			case <-parar:
				return
			default:
			}
			ents, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			mu.Lock()
			for _, e := range ents {
				vistos[e.Name()] = true
			}
			mu.Unlock()
		}
	}()

	out, err := sysd(t, raiz, "cron-set", "/etc/cron.d/grande", "2", "0 5 15 * *")
	close(parar)
	<-hecho
	if err != nil {
		t.Fatalf("cron-set: %v\n%s", err, out)
	}

	mu.Lock()
	defer mu.Unlock()
	for nombre := range vistos {
		if nombre != "grande" && cronLeeria(nombre) {
			t.Errorf("apareció %q en /etc/cron.d: cron lo leería como un segundo crontab", nombre)
		}
	}
	if len(vistos) < 2 {
		t.Logf("aviso: solo se vio %v, el muestreo puede no haber pillado la ventana", vistos)
	}
}
