// locale_test.go — todo lo que lanza executil corre con LC_ALL=C, para que la
// salida que parseamos no cambie con el idioma del host (#252).
package executil

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRunForcesTheCLocale(t *testing.T) {
	t.Cleanup(func() { SetSudoForTest(false) })
	SetSudoForTest(false)
	// Un locale heredado del entorno que NO debe ganar.
	t.Setenv("LANG", "es_ES.UTF-8")
	t.Setenv("LC_TIME", "es_ES.UTF-8")

	out, err := Run(context.Background(), 10*time.Second, "sh", "-c",
		"printf '%s|%s|%s' \"$LC_ALL\" \"$LANG\" \"$LC_TIME\"")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(string(out), "|")
	if got[0] != "C" {
		t.Errorf("LC_ALL=%q, esperaba \"C\"", got[0])
	}
	// LANG sigue ahí, pero LC_ALL manda sobre él y sobre cualquier LC_*.
	if got[1] != "es_ES.UTF-8" {
		t.Errorf("LANG=%q: el resto del entorno debería heredarse intacto", got[1])
	}
}

// El mismo trato para los comandos directos, que son los de los pipelines.
func TestNewCommandDirectForcesTheCLocale(t *testing.T) {
	t.Setenv("LC_ALL", "es_ES.UTF-8")

	cmd := NewCommandDirect(context.Background(), "sh", "-c", "printf %s \"$LC_ALL\"")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "C" {
		t.Errorf("LC_ALL=%q, esperaba \"C\" incluso con uno puesto en el entorno", out)
	}
}
