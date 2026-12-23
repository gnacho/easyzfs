package updater

import (
	"errors"
	"os"
	"testing"
)

// #415: si la descarga falla, no queda un pending-apply que luego nombre una
// versión que nunca se instaló.
func TestStageFallidoBorraElPending(t *testing.T) {
	u := newTestUpdater(t)
	err := u.stage("2.9.40", func(string) error { return errors.New("sin red") })
	if err == nil {
		t.Fatal("stage con descarga fallida no devolvió error")
	}
	if _, e := os.Stat(u.pendingFile()); !os.IsNotExist(e) {
		t.Fatalf("el pending-apply sigue ahí tras el fallo (stat: %v)", e)
	}
	if _, e := os.Stat(u.RestartFlag()); !os.IsNotExist(e) {
		t.Fatalf("se tocó el flag de reinicio tras el fallo (stat: %v)", e)
	}
}

func TestStageCorrectoDejaPendingYFlag(t *testing.T) {
	u := newTestUpdater(t)
	err := u.stage("2.9.40", func(dst string) error { return os.WriteFile(dst, []byte("bin"), 0o644) })
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	for _, f := range []string{u.pendingFile(), u.RestartFlag()} {
		if _, e := os.Stat(f); e != nil {
			t.Errorf("falta %s: %v", f, e)
		}
	}
	if st, e := os.Stat(u.NewBinary()); e != nil || st.Mode()&0o111 == 0 {
		t.Errorf("binario nuevo sin bit de ejecución: %v %v", st, e)
	}
}

// #415: el aviso nombra la versión que corre, no la registrada en el intento.
func TestConsumePendingNombraLaVersionEnEjecucion(t *testing.T) {
	u := newTestUpdater(t) // corre 2.9.38
	if err := u.WritePendingApply("2.9.36", "2.9.37"); err != nil {
		t.Fatal(err)
	}
	p := u.ConsumePendingApply()
	if p == nil {
		t.Fatal("ConsumePendingApply devolvió nil con la versión cambiada")
	}
	if p.FromVersion != "2.9.36" || p.ToVersion != "2.9.38" {
		t.Errorf("got from=%s to=%s, want from=2.9.36 to=2.9.38", p.FromVersion, p.ToVersion)
	}
	if _, e := os.Stat(u.pendingFile()); !os.IsNotExist(e) {
		t.Errorf("el pending-apply no se consumió (stat: %v)", e)
	}
}
