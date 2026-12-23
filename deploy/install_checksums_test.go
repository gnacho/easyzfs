// install_checksums_test.go — qué fichero de checksums elige install.sh.
//
// Lo que no puede volver a pasar: la elección era una cadena
// `curl A && want=A || curl B && want=B`, y en bash `&&` y `||` tienen la misma
// precedencia y asocian por la izquierda, así que con A presente la última
// asignación se ejecutaba igual y `want` acababa en B, el fichero que no está.
// La verificación sha256 se saltaba sola y el aviso decía que la release no
// publicaba checksums, que era falso (#314).
package deploy

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// curlSegunExistan — curl de mentira: responde 0 solo a las URLs cuyo nombre de
// fichero esté en EXISTEN (separados por espacios).
const curlSegunExistan = `#!/usr/bin/env bash
url=""
for a in "$@"; do
  case "$a" in https://*) url="$a" ;; esac
done
base="${url##*/}"
for f in ${EXISTEN:-}; do
  [ "$f" = "$base" ] && exit 0
done
exit 22
`

func resolveChecksums(t *testing.T, existen string) string {
	t.Helper()
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	funcs := extractFuncs(t, string(src), "resolve_checksums_url")

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "curl"), []byte(curlSegunExistan), 0o755); err != nil {
		t.Fatal(err)
	}

	script := `set -euo pipefail
` + funcs + `
resolve_checksums_url "https://ejemplo/releases/download/v3.0.0" "x86_64"
`
	cmd := exec.Command("bash", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"EXISTEN="+existen,
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve_checksums_url falló (%v): %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestResolveChecksumsURL(t *testing.T) {
	casos := []struct {
		nombre, existen, quiero string
	}{
		// El caso de #314 y el de las releases de hoy: solo checksums.txt.
		{"solo el nombre nuevo", "checksums.txt", "https://ejemplo/releases/download/v3.0.0/checksums.txt"},
		// Releases antiguas: un fichero por arquitectura.
		{"solo el nombre por arquitectura", "checksums-x86_64.txt", "https://ejemplo/releases/download/v3.0.0/checksums-x86_64.txt"},
		// Si están los dos, manda el nuevo.
		{"los dos", "checksums.txt checksums-x86_64.txt", "https://ejemplo/releases/download/v3.0.0/checksums.txt"},
		// Sin checksums: cadena vacía, y es el instalador quien avisa y pregunta.
		{"ninguno", "", ""},
		// Un fichero de OTRA arquitectura no vale: verificar con él daría un
		// sha256 que no es el del asset y pararía la instalación por lo que no es.
		{"solo otra arquitectura", "checksums-aarch64.txt", ""},
	}
	for _, c := range casos {
		got := resolveChecksums(t, c.existen)
		if got != c.quiero {
			t.Errorf("%s: con EXISTEN=%q devolvió %q, esperaba %q", c.nombre, c.existen, got, c.quiero)
		}
	}
}

// Y el aviso de "la release no publica checksums" solo puede salir cuando de
// verdad no hay ninguno: si se vuelve a elegir un fichero inexistente teniendo
// uno bueno, la verificación se salta y el mensaje miente.
func TestLaRamaDeURLExplicitaNoEligeUnFicheroQueNoExiste(t *testing.T) {
	src, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	texto := string(src)
	// La elección vive en una función propia y la rama explícita la usa.
	if !strings.Contains(texto, `want_sums="$(resolve_checksums_url "$rel_base" "$ARCH")"`) {
		t.Error("la rama de URL explícita ya no elige el checksums con resolve_checksums_url")
	}
	// Y no vuelve a haber una cadena `&& … || … && …` decidiendo el fichero:
	// en bash eso ejecuta la última asignación aunque la primera haya ido bien.
	for _, linea := range strings.Split(texto, "\n") {
		l := strings.TrimSpace(linea)
		if strings.Contains(l, "want_sums=") && strings.Contains(l, "||") && strings.Contains(l, "&&") {
			t.Errorf("la elección del checksums vuelve a depender de una cadena && / ||: %s", l)
		}
	}
}
