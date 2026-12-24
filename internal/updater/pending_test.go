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

// El apply que instaló la versión que corre se confirma una vez.
func TestConsumePendingConfirmaElApplyQueInstaloLaVersion(t *testing.T) {
	u := newTestUpdater(t) // corre 2.9.38
	if err := u.WritePendingApply("2.9.36", "v2.9.38"); err != nil {
		t.Fatal(err)
	}
	p := u.ConsumePendingApply()
	if p == nil || p.FromVersion != "2.9.36" || p.ToVersion != "2.9.38" {
		t.Fatalf("got %+v, want from=2.9.36 to=2.9.38", p)
	}
	if u.ConsumePendingApply() != nil {
		t.Error("se confirmó dos veces")
	}
}

// #415 y #397: un registro de un apply que no terminó, con la versión cambiada
// después por otra vía, no se anuncia como actualización (ni con la versión
// registrada ni con la que corre) y se borra.
func TestConsumePendingViejoDeOtraVersionNoSeAnuncia(t *testing.T) {
	u := newTestUpdater(t) // corre 2.9.38
	if err := u.WritePendingApply("2.9.33", "2.9.34"); err != nil {
		t.Fatal(err)
	}
	if p := u.ConsumePendingApply(); p != nil {
		t.Fatalf("anunció un apply viejo: %+v", p)
	}
	if _, e := os.Stat(u.pendingFile()); !os.IsNotExist(e) {
		t.Errorf("el pending-apply no se borró (stat: %v)", e)
	}
}

// Si la versión no cambió, el apply falló: nada que anunciar.
func TestConsumePendingSinCambioDeVersionNoSeAnuncia(t *testing.T) {
	u := newTestUpdater(t)
	if err := u.WritePendingApply("2.9.38", "2.9.39"); err != nil {
		t.Fatal(err)
	}
	if p := u.ConsumePendingApply(); p != nil {
		t.Fatalf("anunció un apply fallido: %+v", p)
	}
}
