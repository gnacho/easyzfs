// timeout_test.go — el timeout de las variantes de Run tiene que cumplirse
// también cuando el comando real es un NIETO del proceso que lanzamos, que es
// lo que pasa en la instalación por defecto: `sudo` hace fork+wait, no exec.
package executil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// forkingSudo instala en el PATH un `sudo` falso que FORKEA y espera, como el
// de verdad. Comprobado con ps en un host con la instalación por defecto:
//
//	PID      PPID     ARGS
//	3254503  3254501  sudo -n /usr/bin/sleep 4
//	3254506  3254503  /usr/bin/sleep 4
//
// Ojo: un `sudo` falso que acabe en `exec "$@"` NO sirve para esto, porque
// reemplaza el proceso en vez de crear un hijo y el nieto nunca existe.
func forkingSudo(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\n" +
		"while [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\n" +
		"\"$@\" &\n" +
		"wait\n"
	if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// margen tolerado entre el timeout y lo que tarda la llamada en volver. El
// comando de la prueba dura 5 s, así que cualquier fallo real se pasa de largo.
const slack = 2500 * time.Millisecond

func TestRunEnforcesTimeoutThroughSudo(t *testing.T) {
	forkingSudo(t)
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })
	SetHostNSForTest(false)

	for _, sudo := range []bool{false, true} {
		t.Run(map[bool]string{false: "root (sin sudo)", true: "usuario (con sudo)"}[sudo], func(t *testing.T) {
			SetSudoForTest(sudo)
			start := time.Now()
			_, err := Run(context.Background(), 500*time.Millisecond, "sleep", "5")
			el := time.Since(start)
			if err == nil {
				t.Fatal("esperaba error de timeout")
			}
			if el > 500*time.Millisecond+slack {
				t.Errorf("Run volvió tras %s con un timeout de 500ms: el SIGKILL no alcanzó al comando real", el.Round(10*time.Millisecond))
			}
		})
	}
}

// Las cuatro variantes comparten cuerpo (runWith), pero se fija el contrato en
// las cuatro: la que se olvide de pasar por ahí lo nota aquí.
func TestAllRunVariantsEnforceTimeout(t *testing.T) {
	forkingSudo(t)
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })
	SetHostNSForTest(false)
	SetSudoForTest(true)

	variants := map[string]func(context.Context, time.Duration) ([]byte, error){
		"Run": func(c context.Context, d time.Duration) ([]byte, error) {
			return Run(c, d, "sleep", "5")
		},
		"RunTolerant": func(c context.Context, d time.Duration) ([]byte, error) {
			return RunTolerant(c, d, "sleep", "5")
		},
		"RunStdin": func(c context.Context, d time.Duration) ([]byte, error) {
			return RunStdin(c, d, nil, "sleep", "5")
		},
		// RunDirect no eleva, así que no hay nieto por sudo; el nieto lo pone
		// el propio comando (un pipeline, como los de replicación).
		"RunDirect": func(c context.Context, d time.Duration) ([]byte, error) {
			return RunDirect(c, d, "bash", "-c", "sleep 5 | cat")
		},
	}
	for name, fn := range variants {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if _, err := fn(context.Background(), 500*time.Millisecond); err == nil {
				t.Fatal("esperaba error de timeout")
			}
			if el := time.Since(start); el > 500*time.Millisecond+slack {
				t.Errorf("%s volvió tras %s con un timeout de 500ms", name, el.Round(10*time.Millisecond))
			}
		})
	}
}

// Un comando que termina a tiempo tiene que seguir devolviendo su salida: el
// grupo de procesos y WaitDelay no pueden truncar nada.
func TestTimeoutPlumbingDoesNotBreakNormalRuns(t *testing.T) {
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })
	SetSudoForTest(false)
	SetHostNSForTest(false)

	out, err := Run(context.Background(), 5*time.Second, "printf", "hola")
	if err != nil || string(out) != "hola" {
		t.Fatalf("Run: out=%q err=%v", out, err)
	}
	// Salida más grande que el buffer de una tubería (64 KiB), para que el
	// comando dependa de que seguimos drenando stdout mientras corre.
	out, err = RunDirect(context.Background(), 10*time.Second, "bash", "-c", "head -c 200000 /dev/zero | tr '\\0' 'x'")
	if err != nil || len(out) != 200000 {
		t.Fatalf("RunDirect salida grande: len=%d err=%v", len(out), err)
	}
}
