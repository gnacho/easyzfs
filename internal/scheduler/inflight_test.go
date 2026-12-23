package scheduler

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
)

// arnesInFlight monta un scheduler con un zpool falso que se queda en
// "dentro" hasta que exista el fichero de liberación. Así el solape se decide
// por ESTADO (cuántas veces entró) y no por huecos de reloj de pared.
func arnesInFlight(t *testing.T, schedule string) (s *Scheduler, st *Store, id int64, entradas func() int, soltar func()) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zpool.log")
	gate := filepath.Join(dir, "soltar")
	zpool := "#!/bin/sh\necho IN >> " + logFile + "\nwhile [ ! -f " + gate + " ]; do sleep 0.02; done\nexit 0\n"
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
