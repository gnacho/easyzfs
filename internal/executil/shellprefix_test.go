package executil

import (
	"strings"
	"testing"
)

// ShellPrefix se usa para construir pipelines de shell y command() para
// ejecutar directamente: tienen que decidir lo mismo o un pipeline acabaría
// corriendo con privilegios distintos de los del resto de la aplicación.
func TestShellPrefixMatchesCommandPolicy(t *testing.T) {
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })

	for _, tc := range []struct{ sudo, hostns bool }{
		{false, false}, {true, false}, {false, true}, {true, true},
	} {
		SetSudoForTest(tc.sudo)
		SetHostNSForTest(tc.hostns)
		for _, name := range []string{"zfs", "zpool", "smartctl", "dd"} {
			gotName, gotArgs := command(name, []string{"arg1"})
			direct := strings.Join(append([]string{gotName}, gotArgs...), " ")
			shell := ShellPrefix(name) + name + " arg1"
			if direct != shell {
				t.Errorf("sudo=%v hostns=%v %s: command() da %q y ShellPrefix da %q",
					tc.sudo, tc.hostns, name, direct, shell)
			}
		}
	}
}

// Y sin privilegios ni namespace el prefijo tiene que ser vacío, no " ".
func TestShellPrefixEmptyAsRoot(t *testing.T) {
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })
	SetSudoForTest(false)
	SetHostNSForTest(false)
	if p := ShellPrefix("zfs"); p != "" {
		t.Errorf("ShellPrefix como root = %q, esperado vacío", p)
	}
}
