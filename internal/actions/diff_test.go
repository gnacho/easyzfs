// diff_test.go — columnas de 'zfs diff -FHt' (issue #279). El parseo estaba
// dentro de la función que ejecuta zfs, así que no había forma de probarlo y
// nadie vio que -F mete una columna extra y desplaza la ruta.
package actions

import "testing"

// Salida literal de 'zfs diff -FHt tank@a tank@b', con las tres formas que
// imprime lib/libzfs/libzfs_diff.c:
//
//	print_file()         ts \t cambio \t tipo \t ruta
//	print_rename()       ts \t R      \t tipo \t vieja \t nueva
//	print_link_change()  ts \t M      \t tipo \t ruta \t (+1)
const diffFHt = "1755043200.000000000\tM\t/\t/tank/docs\n" +
	"1755043201.123456789\t+\tF\t/tank/docs/nuevo.txt\n" +
	"1755043202.000000000\t-\tF\t/tank/docs/borrado.txt\n" +
	"1755043203.000000000\tR\tF\t/tank/docs/viejo.txt\t/tank/docs/nuevo-nombre.txt\n" +
	"1755043204.000000000\tM\tF\t/tank/docs/enlazado.txt\t(+1)\n" +
	"1755043205.000000000\t+\t@\t/tank/docs/enlace\n"

func TestParseDiffLines(t *testing.T) {
	got := parseDiffLines(diffFHt)
	quiero := []DiffEntry{
		{Type: "M", FileType: "/", Path: "/tank/docs"},
		{Type: "+", FileType: "F", Path: "/tank/docs/nuevo.txt"},
		{Type: "-", FileType: "F", Path: "/tank/docs/borrado.txt"},
		{Type: "R", FileType: "F", Path: "/tank/docs/viejo.txt",
			NewPath: "/tank/docs/nuevo-nombre.txt"},
		// 5 campos pero NO es un rename: el quinto es el delta de enlaces
		// duros, y la ruta nueva tiene que quedarse vacía.
		{Type: "M", FileType: "F", Path: "/tank/docs/enlazado.txt"},
		{Type: "+", FileType: "@", Path: "/tank/docs/enlace"},
	}
	if len(got) != len(quiero) {
		t.Fatalf("entradas = %d, esperaba %d: %+v", len(got), len(quiero), got)
	}
	for i := range quiero {
		if got[i] != quiero[i] {
			t.Errorf("entrada %d:\n  got    %+v\n  quiero %+v", i, got[i], quiero[i])
		}
	}
}

// Ninguna ruta puede ser uno de los caracteres de get_what(): si eso pasa, se
// está publicando la columna del tipo de fichero como si fuera la ruta.
func TestParseDiffLinesNoDevuelveElTipoComoRuta(t *testing.T) {
	for _, e := range parseDiffLines(diffFHt) {
		if len(e.Path) == 1 {
			t.Errorf("path = %q: eso es el carácter del tipo de fichero, no una ruta", e.Path)
		}
		if e.Path == "" || e.Path[0] != '/' {
			t.Errorf("path = %q, esperaba una ruta absoluta", e.Path)
		}
		if e.FileType == "" || len(e.FileType) != 1 {
			t.Errorf("file_type = %q, esperaba un solo carácter", e.FileType)
		}
	}
}

// Un rename publica la ruta NUEVA en new_path, no otra vez la vieja.
func TestParseDiffLinesRename(t *testing.T) {
	var r *DiffEntry
	for i, e := range parseDiffLines(diffFHt) {
		if e.Type == "R" {
			r = &parseDiffLines(diffFHt)[i]
		}
	}
	if r == nil {
		t.Fatal("ningún rename parseado")
	}
	if r.NewPath == r.Path {
		t.Errorf("new_path = path = %q: se está repitiendo la ruta vieja", r.Path)
	}
	if r.NewPath != "/tank/docs/nuevo-nombre.txt" {
		t.Errorf("new_path = %q, esperaba /tank/docs/nuevo-nombre.txt", r.NewPath)
	}
}

// Líneas que no pueden venir de 'zfs diff -FHt': con estas opciones toda línea
// trae al menos cuatro columnas, así que las cortas se descartan en vez de
// convertirse en una entrada con la ruta en el campo equivocado.
func TestParseDiffLinesDescartaLineasCortas(t *testing.T) {
	for _, mala := range []string{
		"",
		"\n\n",
		"M\t/tank/docs",
		"1755043200.000000000\tM\t/tank/docs",
		"basura sin tabuladores",
	} {
		if got := parseDiffLines(mala); len(got) != 0 {
			t.Errorf("parseDiffLines(%q) = %+v, esperaba vacío", mala, got)
		}
	}
}

// Una ruta con espacios sobrevive: el separador es el tabulador.
func TestParseDiffLinesRutaConEspacios(t *testing.T) {
	got := parseDiffLines("1755043200.000000000\t+\tF\t/tank/docs/con espacios y , comas.txt\n")
	if len(got) != 1 {
		t.Fatalf("entradas = %d, esperaba 1", len(got))
	}
	if got[0].Path != "/tank/docs/con espacios y , comas.txt" {
		t.Errorf("path = %q", got[0].Path)
	}
}
