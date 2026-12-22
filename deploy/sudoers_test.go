// sudoers_test.go — cruza las dos listas que antes se mantenían a mano por
// separado: los comandos que executil eleva con `sudo -n` y los que el sudoers
// generado por install.sh autoriza. Mientras no coincidieron, `ssh`, `dd`,
// `arc_summary` y sobre todo `bash` (el shell del pipeline de replicación) se
// lanzaban con sudo sin estar autorizados, y sudo los rechazaba con un escueto
// "a password is required" (issue #235).
package deploy

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// elevatingFuncs — las funciones de executil que anteponen sudo. RunDirect y
// NewCommandDirect existen precisamente para quedarse fuera de esta lista.
var elevatingFuncs = map[string]bool{
	"Run": true, "RunTolerant": true, "RunStdin": true, "NewCommand": true,
}

// nonLiteralCommands — invocaciones cuyo comando no es un literal, revisadas a
// mano. El valor es el binario que acaban ejecutando.
//
// Limitación conocida: el escaneo solo resuelve literales y los identificadores
// de aquí. Un comando que venga de un slice recorrido en un for (como el
// respaldo zarcsummary/arc_summary de collectors/perf.go) NO se ve, así que
// esto acota la deriva pero no la cierra del todo.
var nonLiteralCommands = map[string]string{
	"sysdHelper": "easyzfs-sysd",
}

// authorisedCommands ejecuta write_sudoers() de install.sh en DRY-RUN y
// devuelve los basename de los binarios que autoriza.
func authorisedCommands(t *testing.T) map[string]bool {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	script := `set -euo pipefail
SVC_USER="easyzfs"
SUDOERS_PATH="$1/sudoers"
SYSD_HELPER="/usr/local/libexec/easyzfs-sysd"
HOSTNS_HELPER="/usr/local/libexec/easyzfs-hostns"
DRY_RUN=1
info() { printf '%s\n' "$*"; }
` + extractFuncs(t, string(src), "write_sudoers") + `
write_sudoers
`
	out, err := exec.Command("bash", "-c", script, "bash", t.TempDir()).CombinedOutput()
	if err != nil {
		t.Fatalf("write_sudoers: %v\n%s", err, out)
	}
	var rule string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "NOPASSWD:") {
			rule = l[strings.Index(l, "NOPASSWD:")+len("NOPASSWD:"):]
		}
	}
	if rule == "" {
		t.Fatalf("no se encontró la regla NOPASSWD en la salida:\n%s", out)
	}
	got := map[string]bool{}
	for _, spec := range strings.Split(rule, ",") {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			continue
		}
		// "/usr/sbin/hdparm -y /dev/*" → "hdparm"
		got[filepath.Base(strings.Fields(spec)[0])] = true
	}
	if len(got) == 0 {
		t.Fatalf("regla sin comandos: %q", rule)
	}
	return got
}

// elevatedCommands recorre el árbol y devuelve, por comando, dónde se eleva.
func elevatedCommands(t *testing.T) map[string][]string {
	t.Helper()
	root, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string][]string{}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "web", "node_modules", "dist", ".git", "docs":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return nil // un fuente que no parsea ya lo delata el build
		}
		rel, _ := filepath.Rel(root, path)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			var idx int
			switch {
			case sel.Sel.Name == "RunStdin":
				idx = 3 // (ctx, timeout, stdin, name, …)
			case elevatingFuncs[sel.Sel.Name]:
				idx = 2 // (ctx, timeout|–, name, …)
				if sel.Sel.Name == "NewCommand" {
					idx = 1 // (ctx, name, …)
				}
			case sel.Sel.Name == "Start":
				// longops.Manager.Start(typ, target, name, args…). Se descarta
				// cualquier otro .Start() por la forma de los argumentos.
				idx = 2
			default:
				return true
			}
			if len(call.Args) <= idx {
				return true
			}
			switch arg := call.Args[idx].(type) {
			case *ast.BasicLit:
				if arg.Kind != token.STRING {
					return true
				}
				name, uerr := strconv.Unquote(arg.Value)
				if uerr != nil || name == "" {
					return true
				}
				pos := fset.Position(call.Pos())
				found[filepath.Base(name)] = append(found[filepath.Base(name)],
					rel+":"+strconv.Itoa(pos.Line))
			case *ast.Ident:
				if bin, ok := nonLiteralCommands[arg.Name]; ok {
					pos := fset.Position(call.Pos())
					found[bin] = append(found[bin], rel+":"+strconv.Itoa(pos.Line))
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Todo comando que se eleve tiene que estar en el sudoers. Al revés no: el
// sudoers puede autorizar de más (hostns helper, que executil resuelve solo).
func TestEveryElevatedCommandIsAuthorised(t *testing.T) {
	authorised := authorisedCommands(t)
	// easyzfs-hostns lo antepone executil por su cuenta, no hay call site.
	authorised["easyzfs-hostns"] = true

	elevated := elevatedCommands(t)
	if len(elevated) < 5 {
		t.Fatalf("solo se encontraron %d comandos elevados (%v): el escaneo no está viendo el árbol", len(elevated), elevated)
	}
	var missing []string
	for cmd, sites := range elevated {
		if !authorised[cmd] {
			missing = append(missing, cmd+" ("+strings.Join(sites, ", ")+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("comandos lanzados con `sudo -n` que el sudoers de install.sh NO autoriza:\n  %s\n\n"+
			"sudo los rechaza con \"a password is required\" y la función falla entera. Opciones:\n"+
			"  - si el comando NO necesita root: usar RunDirect / NewCommandDirect / StartDirect;\n"+
			"  - si lo necesita: añadirlo a write_sudoers() y a deploy/easyzfs.sudoers, con los\n"+
			"    argumentos restringidos al uso real.\n"+
			"NUNCA autorizar un intérprete (bash, sh) ni ssh: equivale a conceder root sin límite.",
			strings.Join(missing, "\n  "))
	}
}

// El shell del pipeline de replicación NO puede ir elevado, y el sudoers no
// puede autorizar un intérprete ni ssh: cualquiera de las dos cosas es root sin
// restricción (`bash -c`, `ssh -o ProxyCommand=…`).
func TestNoInterpreterIsEverElevated(t *testing.T) {
	forbidden := map[string]bool{"bash": true, "sh": true, "ssh": true, "env": true, "python3": true}
	for cmd, sites := range elevatedCommands(t) {
		if forbidden[cmd] {
			t.Errorf("%s se lanza con sudo en %s: elevar un intérprete o ssh concede root sin límite; usa la variante Direct",
				cmd, strings.Join(sites, ", "))
		}
	}
	for cmd := range authorisedCommands(t) {
		if forbidden[cmd] {
			t.Errorf("el sudoers generado autoriza %s: equivale a NOPASSWD: ALL", cmd)
		}
	}
}

// rulesIn extrae de un texto los basename autorizados por su regla NOPASSWD.
func rulesIn(t *testing.T, path string) map[string]bool {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Solo la regla de verdad: el README menciona "NOPASSWD: ALL" en prosa
	// para explicar por qué bash y ssh no están.
	var rule string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "easyzfs ALL=(root) NOPASSWD:") {
			rule = l[strings.Index(l, "NOPASSWD:")+len("NOPASSWD:"):]
		}
	}
	if rule == "" {
		t.Fatalf("%s no tiene la regla 'easyzfs ALL=(root) NOPASSWD: …'", path)
	}
	out := map[string]bool{}
	for _, spec := range strings.Split(rule, ",") {
		if spec = strings.TrimSpace(spec); spec != "" {
			out[filepath.Base(strings.Fields(spec)[0])] = true
		}
	}
	return out
}

// Los README publican la regla textualmente: es una copia más que derivó
// (le faltaban dd y el helper de namespace), así que se compara igual.
func TestReadmeSudoersMatchesGenerated(t *testing.T) {
	gen := authorisedCommands(t)
	for _, f := range []string{"../README.md", "../README.es.md"} {
		for c := range rulesIn(t, f) {
			if !gen[c] {
				t.Errorf("%s autoriza %s y write_sudoers no lo genera", f, c)
			}
		}
		doc := rulesIn(t, f)
		for c := range gen {
			if !doc[c] {
				t.Errorf("%s no documenta %s, que el instalador sí autoriza", f, c)
			}
		}
	}
}

// El fichero de referencia que documenta la política tiene que autorizar lo
// mismo que el instalador escribe de verdad. Mientras discreparon, el de
// referencia tenía `dd` y el generado no, así que el botón de identificar disco
// funcionaba en las instalaciones antiguas y fallaba en las nuevas.
func TestReferenceSudoersMatchesGenerated(t *testing.T) {
	ref := rulesIn(t, "easyzfs.sudoers")
	gen := authorisedCommands(t)
	var diff []string
	for c := range gen {
		if !ref[c] {
			diff = append(diff, "falta en easyzfs.sudoers: "+c)
		}
	}
	for c := range ref {
		if !gen[c] {
			diff = append(diff, "sobra en easyzfs.sudoers (write_sudoers no lo genera): "+c)
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Errorf("el sudoers de referencia y el generado no autorizan lo mismo:\n  %s", strings.Join(diff, "\n  "))
	}
}
