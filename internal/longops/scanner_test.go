// scanner_test.go — una operación larga cuya salida el scanner no puede leer
// tiene que TERMINAR, no quedarse en 'running' para siempre (#333).
//
// watch drena la salida a EOF antes de llamar a Wait(), que es lo correcto
// mientras el scanner llegue hasta el final. Si se rinde antes -una línea mayor
// que su búfer de 1 MB, un error de lectura- vuelve con el proceso todavía
// escribiendo, la tubería se llena, el proceso se bloquea en write() y Wait()
// espera a alguien que ya no puede terminar. La operación se queda en 'running'
// hasta que alguien la cancele a mano.
package longops

import (
	"testing"
	"time"

	"easyzfs/internal/hub"
)

func TestUnaSalidaIlegibleNoDejaLaOpColgada(t *testing.T) {
	m := New(hub.NewHub())
	// Una línea de 2 MB y después relleno infinito: el scanner se rinde con la
	// primera y el proceso sigue escribiendo.
	op, err := m.StartDirect("rewrite", "tank/docs", "sh", "-c",
		`head -c 2000000 /dev/zero | tr '\0' 'x'; printf '\n'; while true; do printf 'relleno\n'; done`)
	if err != nil {
		t.Fatal(err)
	}

	plazo := time.After(15 * time.Second)
	for {
		got, err := m.Get(op.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != StatusRunning {
			if got.Ended == nil {
				t.Errorf("la op acabó en %q sin fecha de fin", got.Status)
			}
			return
		}
		select {
		case <-plazo:
			t.Fatal("la operación sigue en 'running' 15 s después: el scanner se rindió, " +
				"nadie drena la tubería y Wait() espera a un proceso bloqueado en write()")
		case <-time.After(20 * time.Millisecond):
		}
	}
}
