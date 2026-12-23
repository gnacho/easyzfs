package replication

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #408: si el destino ha desaparecido, force_full lo recrea con un envío
// completo sin intentar destruirlo.
func TestDestinoBorradoConForceFullSeRecrea(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	j.ForceFull = true
	primerEnvio(t, r, j)
	if err := os.Remove(filepath.Join(stateDir, "dest_bak_a")); err != nil {
		t.Fatal(err)
	}
	if err := r.run(context.Background(), j); err != nil {
		t.Fatalf("debería recrear el destino con un envío completo: %v", err)
	}
	l := readLog(t, logFile)
	if strings.Contains(l, "zfs destroy -r bak/a") {
		t.Errorf("intentó destruir un destino que no existe:\n%s", l)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "dest_bak_a")); err != nil {
		t.Errorf("el destino no se ha recreado: %v", err)
	}
}

// #408: sin force_full, error claro y sin envío completo.
func TestDestinoBorradoSinForceFullLoExplica(t *testing.T) {
	logFile, stateDir := fakeBin(t)
	r := newTestRunner(t)
	j := localJob()
	primerEnvio(t, r, j)
	os.Remove(filepath.Join(stateDir, "dest_bak_a"))
	err := r.run(context.Background(), j)
	if err == nil || !strings.Contains(err.Error(), "no existe") {
		t.Fatalf("esperaba el error de destino inexistente, dio %v", err)
	}
	if n := strings.Count(readLog(t, logFile), "zfs send -v tank/a@"); n != 1 {
		t.Errorf("solo debía haber el envío completo inicial, hay %d", n)
	}
}
