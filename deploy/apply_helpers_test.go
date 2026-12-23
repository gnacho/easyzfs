// apply_helpers_test.go — sincronización de los helpers privilegiados al
// aplicar una versión. Los helpers viajan dentro del binario y easyzfs-apply.sh
// los pone al día con el binario recién instalado; antes no se tocaban nunca y
// un host con el binario al día corría el easyzfs-sysd del día de la
// instalación (#290).
//
// El binario de mentira responde a -helpers y -write-helper igual que el de
// verdad, así que lo que se prueba es el script tal cual está en el repo.
package deploy

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// helperFalso — una entrada del catálogo que publica el binario de mentira.
type helperFalso struct {
	nombre    string
	modo      string // tal como lo imprime el binario: %o, sin cero inicial
	ruta      string
	contenido string // lo que devuelve -write-helper
	sha       string // lo que anuncia -helpers; vacío = el de contenido
}

// comillaSh — una cadena como literal de shell entre comillas simples, con los
// saltos de línea TAL CUAL. Con %q de Go el binario de mentira escribía `\n`
// literales y lo extraído no cuadraba con su hash, así que el script avisaba y
// no actualizaba nada: el test fallaba por el test, no por el script.
func comillaSh(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sha256De(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// writeExeConHelpers — un "binario" que, además de -version, publica un
// catálogo de helpers y sabe volcarlos, que es de lo que tira el script.
func (e *applyEnv) writeExeConHelpers(path, version string, hs []helperFalso) {
	e.t.Helper()
	var cat, volcado strings.Builder
	for _, h := range hs {
		sha := h.sha
		if sha == "" {
			sha = sha256De(h.contenido)
		}
		fmt.Fprintf(&cat, "printf '%%s\\n' %s\n", comillaSh(h.nombre+" "+h.modo+" "+h.ruta+" "+sha))
		fmt.Fprintf(&volcado, "    %s) printf '%%s' %s ;;\n", h.nombre, comillaSh(h.contenido))
	}
	body := "#!/usr/bin/env bash\ncase \"${1:-}\" in\n" +
		"  -helpers)\n" + cat.String() + "    ;;\n" +
		"  -write-helper)\n    case \"${2:-}\" in\n" + volcado.String() +
		"    *) echo \"no existe\" >&2; exit 1 ;;\n    esac\n    ;;\n" +
		"  *) echo " + version + " ;;\nesac\n"
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

// runScript — como run(), pero ejecutando una COPIA del script. Hace falta para
// el caso en que el propio easyzfs-apply.sh es uno de los helpers que se
// actualizan: el del repositorio no se toca.
func (e *applyEnv) runScript(script string) (string, error) {
	e.t.Helper()
	cmd := exec.Command(script, e.updDir, e.bin)
	cmd.Env = append(os.Environ(),
		"PATH="+e.pathDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"SYSTEMCTL_LOG="+e.sysLog)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// copiaDelScript — el easyzfs-apply.sh del repositorio, copiado a un temporal.
func copiaDelScript(t *testing.T, dest string) {
	t.Helper()
	data, err := os.ReadFile("easyzfs-apply.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

func escribirHelperEnDisco(t *testing.T, path, contenido string, modo os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contenido), modo); err != nil {
		t.Fatal(err)
	}
	// WriteFile respeta la umask, y aquí el modo es justo lo que se mide.
	if err := os.Chmod(path, modo); err != nil {
		t.Fatal(err)
	}
}

// Lo que no puede volver a pasar: instalar una versión nueva y dejar el helper
// root como estaba. Los arreglos de easyzfs-sysd se quedaban en el repositorio.
func TestApplySincronizaHelperDesfasado(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	ruta := filepath.Join(t.TempDir(), "easyzfs-sysd")
	escribirHelperEnDisco(t, ruta, "#!/bin/sh\n# version vieja\n", 0o600)
	nuevo := "#!/bin/sh\n# version nueva con los arreglos\n"
	e.writeExeConHelpers(e.path("easyzfs.new"), "2.9.38", []helperFalso{
		{nombre: "easyzfs-sysd", modo: "755", ruta: ruta, contenido: nuevo},
	})
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	data, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != nuevo {
		t.Errorf("el helper sigue siendo el viejo:\n%s\n--- salida ---\n%s", string(data), out)
	}
	st, err := os.Stat(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o755 {
		t.Errorf("el helper quedó con modo %04o, el catálogo dice 0755", got)
	}
	// Y lo de siempre sigue pasando: el servicio se reinicia.
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no se reinició el servicio: %q", string(log))
	}
}

// Un helper que no está donde dice el catálogo no se instala desde aquí: este
// script no decide el despliegue inicial, eso es cosa de install.sh. Crear un
// fichero privilegiado en una ruta que el administrador no eligió es peor que
// no hacer nada, y la interfaz avisa de lo que falte.
func TestApplyNoInstalaHelperAusente(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	ruta := filepath.Join(t.TempDir(), "easyzfs-hostns")
	e.writeExeConHelpers(e.path("easyzfs.new"), "2.9.38", []helperFalso{
		{nombre: "easyzfs-hostns", modo: "755", ruta: ruta, contenido: "#!/bin/sh\n"},
	})
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if _, err := os.Stat(ruta); err == nil {
		t.Errorf("creó un helper en una ruta donde no había nada: %s\n%s", ruta, out)
	}
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no se reinició el servicio: %q", string(log))
	}
}

// El host del que venimos corre un binario que no sabe nada de helpers
// empotrados. Eso no es un error: la actualización tiene que terminar igual.
func TestApplyToleraBinarioSinHelpers(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	e.writeExe(e.path("easyzfs.new"), "2.9.38") // solo responde a -version
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply falló con un binario sin helpers: %v\n%s", err, out)
	}
	if got := e.installedVersion(); got != "2.9.38" {
		t.Errorf("el binario instalado dice %q, esperaba 2.9.38\n%s", got, out)
	}
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no se reinició el servicio: %q", string(log))
	}
}

// Si lo extraído no cuadra con el hash que anuncia el catálogo, el helper en
// disco se queda como está. Un helper root a medio escribir es peor que uno
// viejo: el viejo al menos funciona.
func TestApplyNoEscribeHelperQueNoCuadra(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	ruta := filepath.Join(t.TempDir(), "easyzfs-sysd")
	viejo := "#!/bin/sh\n# el que ya estaba\n"
	escribirHelperEnDisco(t, ruta, viejo, 0o755)
	e.writeExeConHelpers(e.path("easyzfs.new"), "2.9.38", []helperFalso{
		// El catálogo anuncia un hash que no es el del contenido que vuelca.
		{nombre: "easyzfs-sysd", modo: "755", ruta: ruta,
			contenido: "#!/bin/sh\n# truncado\n", sha: sha256De("otra cosa")},
	})
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	data, err := os.ReadFile(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != viejo {
		t.Errorf("pisó el helper con algo que no cuadra con su hash:\n%s", string(data))
	}
	if !strings.Contains(out, "AVISO") {
		t.Errorf("no avisó de que no pudo actualizar el helper:\n%s", out)
	}
	// Y no deja temporales rondando por un directorio privilegiado.
	entradas, err := os.ReadDir(filepath.Dir(ruta))
	if err != nil {
		t.Fatal(err)
	}
	for _, en := range entradas {
		if strings.HasPrefix(en.Name(), ".easyzfs-helper.") {
			t.Errorf("dejó un temporal en el directorio del helper: %s", en.Name())
		}
	}
}

// Un helper que ya está al día no se reescribe: nada de cambiarle el inodo ni
// la fecha a un fichero privilegiado en cada actualización.
func TestApplyNoTocaHelperAlDia(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	ruta := filepath.Join(t.TempDir(), "easyzfs-sysd")
	cuerpo := "#!/bin/sh\n# ya es el de esta version\n"
	escribirHelperEnDisco(t, ruta, cuerpo, 0o755)
	antes, err := os.Stat(ruta)
	if err != nil {
		t.Fatal(err)
	}
	e.writeExeConHelpers(e.path("easyzfs.new"), "2.9.38", []helperFalso{
		{nombre: "easyzfs-sysd", modo: "755", ruta: ruta, contenido: cuerpo},
	})
	e.touch(".restart-me")

	out, err := e.run()
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	despues, err := os.Stat(ruta)
	if err != nil {
		t.Fatal(err)
	}
	if !despues.ModTime().Equal(antes.ModTime()) {
		t.Errorf("reescribió un helper que ya estaba al día (mtime %v → %v)\n%s",
			antes.ModTime(), despues.ModTime(), out)
	}
}

// El propio easyzfs-apply.sh es uno de los helpers que se actualizan, así que
// se reescribe a sí mismo mientras la shell lo está leyendo. Tiene que llegar
// al final igualmente: si muere a medias, el servicio se queda sin reiniciar
// con el binario nuevo ya instalado.
func TestApplySeActualizaASiMismoYTermina(t *testing.T) {
	e := newApplyEnv(t, "2.9.37")
	script := filepath.Join(t.TempDir(), "easyzfs-apply.sh")
	copiaDelScript(t, script)
	e.writeExeConHelpers(e.path("easyzfs.new"), "2.9.38", []helperFalso{
		{nombre: "easyzfs-apply.sh", modo: "755", ruta: script,
			contenido: "#!/bin/sh\n# version nueva del script, aun sin ejecutar\n"},
	})
	e.touch(".restart-me")

	out, err := e.runScript(script)
	if err != nil {
		t.Fatalf("el script murió mientras se actualizaba a sí mismo: %v\n%s", err, out)
	}
	if log, _ := os.ReadFile(e.sysLog); !strings.Contains(string(log), "restart easyzfs.service") {
		t.Errorf("no llegó a reiniciar el servicio: %q\n%s", string(log), out)
	}
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "version nueva del script") {
		t.Errorf("no se actualizó a sí mismo:\n%s", string(data)[:min(200, len(data))])
	}
}
