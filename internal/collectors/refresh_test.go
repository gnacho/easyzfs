// refresh_test.go — Refresh espera a una recolecta que ya ve la mutación.
package collectors

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/hub"
)

// fakeMutablePools crea un zpool/zfs falsos cuya lista de pools sale de un
// fichero: el test lo reescribe para simular un 'zpool create'.
func fakeMutablePools(t *testing.T) (poolsFile, logFile string) {
	return fakeMutablePoolsHistory(t, 0)
}

// fakeMutablePoolsHistory — como fakeMutablePools, con 'zpool history' que
// tarda historySleep segundos (pools grandes).
func fakeMutablePoolsHistory(t *testing.T, historySleep int) (poolsFile, logFile string) {
	t.Helper()
	dir := t.TempDir()
	poolsFile = filepath.Join(dir, "pools.txt")
	logFile = filepath.Join(dir, "calls.log")
	zpool := `#!/bin/sh
echo "$@" >> ` + logFile + `
case "$1" in
list) cat ` + poolsFile + ` ;;
history) sleep ` + strconv.Itoa(historySleep) + ` ;;
esac
exit 0
`
	zfs := `#!/bin/sh
echo "$@" >> ` + logFile + `
exit 0
`
	sudo := `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in -*) shift;; *) break;; esac; done
exec "$@"
`
	for name, body := range map[string]string{"zpool": zpool, "zfs": zfs, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writePools(t, poolsFile, "tank")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return poolsFile, logFile
}

func writePools(t *testing.T, file string, names ...string) {
	t.Helper()
	var b strings.Builder
	for _, n := range names {
		b.WriteString(n + "\t1000\t10\t0\tONLINE\n")
	}
	if err := os.WriteFile(file, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func poolNames(c *ZpoolCollector) []string {
	var out []string
	for _, p := range c.Pools() {
		out = append(out, p.Name)
	}
	return out
}

func TestRefreshWaitsForCollectionAfterMutation(t *testing.T) {
	poolsFile, _ := fakeMutablePools(t)
	// Intervalos largos: ningún tick periódico interfiere con el test.
	c := NewZpoolCollector(nil, hub.NewHub(), nil, time.Hour, time.Hour, time.Hour,
		func() int { return 1 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	deadline := time.Now().Add(5 * time.Second)
	for len(c.Pools()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("la primera recolecta no llenó la caché")
		}
		time.Sleep(10 * time.Millisecond)
	}

	writePools(t, poolsFile, "tank", "nuevo")
	rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
	defer rcancel()
	c.Refresh(rctx)
	if rctx.Err() != nil {
		t.Fatal("Refresh volvió por el plazo, no por la recolecta")
	}
	if got := strings.Join(poolNames(c), ","); got != "tank,nuevo" {
		t.Fatalf("tras Refresh la caché debería tener el pool nuevo, tiene %q", got)
	}
}

func TestRefreshConcurrentCallersAllSeeTheirChange(t *testing.T) {
	poolsFile, _ := fakeMutablePools(t)
	c := NewZpoolCollector(nil, hub.NewHub(), nil, time.Hour, time.Hour, time.Hour,
		func() int { return 1 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	writePools(t, poolsFile, "tank", "a", "b")
	done := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() {
			rctx, rcancel := context.WithTimeout(ctx, 5*time.Second)
			defer rcancel()
			c.Refresh(rctx)
			done <- rctx.Err()
		}()
	}
	for i := 0; i < 3; i++ {
		if err := <-done; err != nil {
			t.Fatalf("una espera de Refresh venció: %v", err)
		}
	}
	if got := strings.Join(poolNames(c), ","); got != "tank,a,b" {
		t.Fatalf("caché tras Refresh concurrentes: %q", got)
	}
}

func TestRefreshHonoursContextWithoutRun(t *testing.T) {
	c := NewZpoolCollector(nil, hub.NewHub(), nil, 0, 0, 0, func() int { return 0 })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	c.Refresh(ctx)
	if time.Since(start) > 2*time.Second {
		t.Fatal("Refresh sin bucle Run debería volver al vencer el contexto")
	}
}

// Una lectura lenta de 'zpool history' no debe retener a Refresh: el
// historial va en su propia goroutine.
func TestRefreshNotBlockedBySlowHistory(t *testing.T) {
	poolsFile, logFile := fakeMutablePoolsHistory(t, 4)
	c := NewZpoolCollector(nil, hub.NewHub(), nil, time.Hour, time.Hour, time.Hour,
		func() int { return 1 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	// Espera a que runHistory esté leyendo el historial (lento) del pool.
	deadline := time.Now().Add(5 * time.Second)
	for {
		reading := false
		for _, call := range readCalls(t, logFile) {
			reading = reading || strings.HasPrefix(call, "history")
		}
		if reading {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("runHistory no llegó a leer el historial")
		}
		time.Sleep(10 * time.Millisecond)
	}

	writePools(t, poolsFile, "tank", "nuevo")
	rctx, rcancel := context.WithTimeout(ctx, 2*time.Second)
	defer rcancel()
	c.Refresh(rctx)
	if rctx.Err() != nil {
		t.Fatal("Refresh esperó a que terminara la lectura del historial")
	}
	if got := strings.Join(poolNames(c), ","); got != "tank,nuevo" {
		t.Fatalf("tras Refresh la caché debería tener el pool nuevo, tiene %q", got)
	}
}

// Con Run parado (apagado del servicio) Refresh vuelve al momento en vez de
// esperar a que venza su plazo.
func TestRefreshReturnsOnceRunStopped(t *testing.T) {
	fakeMutablePools(t)
	c := NewZpoolCollector(nil, hub.NewHub(), nil, time.Hour, time.Hour, time.Hour,
		func() int { return 0 })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.Run(ctx); close(done) }()
	cancel()
	<-done

	rctx, rcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer rcancel()
	start := time.Now()
	c.Refresh(rctx)
	if time.Since(start) > time.Second {
		t.Fatalf("Refresh tardó %v con Run parado", time.Since(start))
	}
}
