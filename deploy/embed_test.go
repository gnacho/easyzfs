// embed_test.go — el catálogo de helpers empotrados contra la realidad: los
// ficheros del repositorio y las rutas que usa install.sh. Un catálogo que vive
// en dos sitios acaba divergiendo, y aquí divergir significa escribir un helper
// root en un sitio y buscarlo en otro.
package deploy

import (
	"bytes"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Lo empotrado es exactamente el fichero del repositorio. Parece una perogrullada
// de go:embed, pero lo que se comprueba es el catálogo: que un helper nuevo no
// se quede con el Data de otro por una copia pegada, que es de donde salen la
// mitad de los defectos de esta casa.
func TestHelpersEmpotradosCoincidenConElRepo(t *testing.T) {
	for _, h := range Helpers() {
		data, err := os.ReadFile(h.Name)
		if err != nil {
			t.Errorf("%s: el catálogo nombra un fichero que no está en deploy/: %v", h.Name, err)
			continue
		}
		if !bytes.Equal(data, h.Data) {
			t.Errorf("%s: lo empotrado no es el fichero del repositorio (%d vs %d bytes)",
				h.Name, len(h.Data), len(data))
		}
		if !bytes.HasPrefix(h.Data, []byte("#!")) {
			t.Errorf("%s: lo empotrado no empieza por shebang; ¿Data de otro helper?", h.Name)
		}
		if h.SHA256() != sha256De(string(data)) {
			t.Errorf("%s: SHA256() no es el del contenido", h.Name)
		}
	}
	if len(Helpers()) == 0 {
		t.Fatal("el catálogo está vacío: apply no sincronizaría nada")
	}
}

// Las rutas del catálogo son las que usa install.sh. Si no coinciden, el
// instalador pone el helper en un sitio y apply lo busca en otro, así que no se
// actualiza nunca y además la interfaz avisaría de un fichero ausente que sí
// está, solo que en otra ruta.
func TestRutasDelCatalogoCoincidenConInstall(t *testing.T) {
	data, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	texto := string(data)

	// install.sh guarda algunas rutas en constantes y las usa por variable.
	vars := map[string]string{}
	reVar := regexp.MustCompile(`(?m)^readonly\s+([A-Z_]+)="([^"]+)"`)
	for _, m := range reVar.FindAllStringSubmatch(texto, -1) {
		vars[m[1]] = m[2]
	}
	// Las variables locales (las de un $(...) o un local dentro de una función)
	// no se resuelven y quedan en blanco: install.sh instala cosas que este
	// catálogo no lleva empotradas a propósito, como easyzfs.sudoers, y no es
	// asunto de este test. Lo que sí se exige es que las rutas de los helpers
	// del catálogo se puedan resolver (abajo), que es justo lo que hizo subir
	// la del auto-update semanal a una global (#316).
	expandir := func(s string) string {
		s = strings.Trim(s, `"`)
		if v, ok := strings.CutPrefix(s, "$"); ok {
			return vars[strings.Trim(v, "{}")]
		}
		return s
	}

	// install_deploy_file NOMBRE DESTINO MODO
	instalados := map[string]struct{ path, mode string }{}
	reUso := regexp.MustCompile(`(?m)^\s*install_deploy_file\s+(\S+)\s+(\S+)\s+(\S+)`)
	for _, m := range reUso.FindAllStringSubmatch(texto, -1) {
		instalados[m[1]] = struct{ path, mode string }{expandir(m[2]), m[3]}
	}
	if len(instalados) == 0 {
		t.Fatal("no se encontró ninguna llamada a install_deploy_file: ¿cambió install.sh?")
	}

	for _, h := range Helpers() {
		got, ok := instalados[h.Name]
		if !ok {
			t.Errorf("%s: el catálogo lo lleva empotrado pero install.sh no lo instala", h.Name)
			continue
		}
		if got.path == "" {
			t.Errorf("%s: install.sh lo instala en una variable que no se puede resolver; "+
				"si dejó de ser una constante, este test ya no compara nada", h.Name)
			continue
		}
		if got.path != h.Path {
			t.Errorf("%s: install.sh lo pone en %s y el catálogo dice %s", h.Name, got.path, h.Path)
		}
		modo, err := strconv.ParseUint(strings.TrimPrefix(got.mode, "0"), 8, 32)
		if err != nil {
			t.Errorf("%s: modo ilegible en install.sh: %q", h.Name, got.mode)
			continue
		}
		if uint32(modo) != h.Mode {
			t.Errorf("%s: install.sh lo instala %04o y el catálogo dice %04o", h.Name, modo, h.Mode)
		}
	}
}

// ByName responde por el nombre de deploy/, que es el que publica -helpers y el
// que apply le vuelve a pasar a -write-helper. Pedirlo por cualquier otra cosa
// (la ruta, el basename de la ruta) no devuelve nada, y el script se quedaría
// sin saber por qué.
func TestByName(t *testing.T) {
	for _, h := range Helpers() {
		got, ok := ByName(h.Name)
		if !ok {
			t.Errorf("ByName(%q) no encuentra un helper del catálogo", h.Name)
			continue
		}
		if got.Path != h.Path {
			t.Errorf("ByName(%q) devuelve el helper de %s", h.Name, got.Path)
		}
	}
	if _, ok := ByName("easyzfs.sudoers"); ok {
		t.Error("sudoers no está empotrado a propósito: reescribirlo puede dejar al servicio sin vía de escritura")
	}
	if _, ok := ByName(""); ok {
		t.Error("ByName(\"\") devuelve algo")
	}
}

// Helpers() devuelve una copia: quien la recorra no puede cambiar el catálogo
// que usan los demás.
func TestHelpersDevuelveCopia(t *testing.T) {
	antes := Helpers()
	if len(antes) == 0 {
		t.Fatal("catálogo vacío")
	}
	ruta := antes[0].Path
	antes[0].Path = "/tmp/pisado"
	if Helpers()[0].Path != ruta {
		t.Error("modificar lo devuelto por Helpers() cambia el catálogo")
	}
}
