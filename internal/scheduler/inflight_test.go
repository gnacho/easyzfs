package scheduler

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
)

// zpoolFalso es un zpool de pega que apunta "IN" y se queda dentro hasta que
// exista gate. Sale también si desaparece su directorio o al agotar el tope de
// vueltas (un minuto largo, seis veces lo que espera cualquier test): el test
// escribe gate y acto seguido borra el TempDir, antes de que el sondeo de 20 ms
// lo vea, y un test matado ni siquiera llega a escribirlo. Sin esas dos salidas
// el proceso sobrevivía al test girando para siempre.
func zpoolFalso(dir, logFile, gate string) string {
	return "#!/bin/sh\necho IN >> " + logFile + "\nn=0\n" +
		"while [ ! -f " + gate + " ] && [ -d " + dir + " ] && [ $n -lt 3000 ]; do sleep 0.02; n=$((n+1)); done\nexit 0\n"
}

// arnesInFlight monta un scheduler con un zpool falso que se queda en
// "dentro" hasta que exista el fichero de liberación. Así el solape se decide
// por ESTADO (cuántas veces entró) y no por huecos de reloj de pared.
func arnesInFlight(t *testing.T, schedule string) (s *Scheduler, st *Store, id int64, entradas func() int, soltar func()) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zpool.log")
	gate := filepath.Join(dir, "soltar")
	zpool := zpoolFalso(dir, logFile, gate)
	sudo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"
	for name, body := range map[string]string{"zpool": zpool, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st = NewStore(d)
	id, err = st.Create(context.Background(), &Job{Tipo: "trim", Target: "ssd", Schedule: schedule, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s = New(st, actions.NewService(d), hub.NewHub(), nil)
	entradas = func() int {
		raw, _ := os.ReadFile(logFile)
		return strings.Count(string(raw), "IN")
	}
	soltar = func() { _ = os.WriteFile(gate, nil, 0o644) }
	t.Cleanup(soltar) // que ningún zpool falso se quede colgado al acabar
	return
}

func esperar(t *testing.T, que string, cond func() bool) {
	t.Helper()
	limite := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(limite) {
			t.Fatalf("timeout esperando: %s", que)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// El zpool falso no sobrevive a su test: borrado su directorio sin haber
// escrito el fichero de liberación, sale solo.
func TestElZpoolFalsoSaleAlBorrarseSuDirectorio(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "arnes")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(dir, "zpool.log")
	script := filepath.Join(dir, "zpool")
	if err := os.WriteFile(script, []byte(zpoolFalso(dir, logFile, filepath.Join(dir, "soltar"))), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	hecho := make(chan struct{})
	go func() { _ = cmd.Wait(); close(hecho) }()
	esperar(t, "que el zpool falso entre", func() bool {
		raw, _ := os.ReadFile(logFile)
		return strings.Contains(string(raw), "IN")
	})

	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	select {
	case <-hecho:
	case <-time.After(10 * time.Second):
		t.Fatal("el zpool falso sigue vivo 10 s después de borrarse su directorio: sobreviviría al test")
	}
}

// Doble clic en "Ejecutar ahora": la segunda no lanza nada y lo dice.
func TestRunNowNoSolapaElMismoJob(t *testing.T) {
	s, st, id, entradas, soltar := arnesInFlight(t, "daily@03:00")
	if err := s.RunNow(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	esperar(t, "que la primera ejecución entre en zpool", func() bool { return entradas() == 1 })

	if err := s.RunNow(context.Background(), id); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("segundo RunNow con el job en curso = %v, esperaba ErrAlreadyRunning", err)
	}
	soltar()
	esperar(t, "que la primera termine y quede en el historial", func() bool {
		hs, _ := st.History(context.Background(), 10)
		return len(hs) >= 1
	})
	if n := entradas(); n != 1 {
		t.Errorf("zpool se ejecutó %d veces para un doble RunNow: hubo solape", n)
	}
}

// El tick llegando mientras corre un job lanzado a mano no lo relanza, aunque
// el job siga pareciendo vencido (last_run solo se escribe al terminar).
func TestElTickNoRelanzaUnJobEnCurso(t *testing.T) {
	s, st, id, entradas, soltar := arnesInFlight(t, "hourly@00")
	if err := st.MarkRun(context.Background(), id, time.Now().Add(-2*time.Hour).UTC(), "ok"); err != nil {
		t.Fatal(err)
	}
	if err := s.RunNow(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	esperar(t, "que RunNow entre en zpool", func() bool { return entradas() == 1 })

	// check es síncrono: si relanzara el job se quedaría dentro del zpool falso
	// hasta soltar(). Por eso va en goroutine y se decide por estado, lo que
	// pase antes: que check vuelva (bien) o que zpool entre otra vez (solape).
	hecho := make(chan struct{})
	go func() { s.check(context.Background()); close(hecho) }()
	esperar(t, "que check vuelva o que zpool entre por segunda vez", func() bool {
		select {
		case <-hecho:
			return true
		default:
			return entradas() >= 2
		}
	})
	if n := entradas(); n != 1 {
		t.Errorf("el tick relanzó un job que ya corría: zpool entró %d veces", n)
	}
	soltar()
	<-hecho
}

// Y el slot se libera: terminado el job, se puede volver a lanzar.
func TestElSlotSeLiberaAlTerminar(t *testing.T) {
	s, st, id, entradas, soltar := arnesInFlight(t, "daily@03:00")
	soltar() // zpool falso que sale al momento
	if err := s.RunNow(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	esperar(t, "que la primera termine", func() bool {
		hs, _ := st.History(context.Background(), 10)
		return len(hs) == 1
	})
	esperar(t, "que el slot quede libre", func() bool {
		s.inFlightMu.Lock()
		defer s.inFlightMu.Unlock()
		return len(s.inFlight) == 0
	})
	if err := s.RunNow(context.Background(), id); err != nil {
		t.Errorf("RunNow tras terminar la anterior = %v: el slot no se liberó", err)
	}
	esperar(t, "la segunda ejecución", func() bool { return entradas() == 2 })
}
