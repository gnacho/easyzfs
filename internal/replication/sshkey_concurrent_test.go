package replication

import (
	"os"
	"strings"
	"sync"
	"testing"
)

// #386: varias primeras llamadas a la vez deben acabar con UN par coherente:
// la .pub en disco y todas las respuestas, derivadas de la privada.
func TestEnsureSSHKeyConcurrenteDejaUnParCoherente(t *testing.T) {
	for ronda := 0; ronda < 50; ronda++ {
		r := &Runner{dataDir: t.TempDir()}
		var wg sync.WaitGroup
		devueltas := make([]string, 8)
		fallos := make([]error, 8)
		for j := range devueltas {
			wg.Add(1)
			go func(j int) {
				defer wg.Done()
				devueltas[j], fallos[j] = r.EnsureSSHKey()
			}(j)
		}
		wg.Wait()

		pub, err := derivePub(r.keyPath())
		if err != nil {
			t.Fatal(err)
		}
		linea, err := pubLineFor(pub)
		if err != nil {
			t.Fatal(err)
		}
		linea = strings.TrimSpace(linea)
		disco, err := os.ReadFile(r.keyPath() + ".pub")
		if err != nil {
			t.Fatal(err)
		}
		if strings.TrimSpace(string(disco)) != linea {
			t.Fatalf("ronda %d: la .pub en disco no es la de la clave privada", ronda)
		}
		for j := range devueltas {
			if fallos[j] != nil {
				t.Fatalf("ronda %d, llamada %d: %v", ronda, j, fallos[j])
			}
			if devueltas[j] != linea {
				t.Fatalf("ronda %d, llamada %d: devolvió una clave que no es la de la privada", ronda, j)
			}
		}
	}
}
