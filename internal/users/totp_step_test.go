// totp_step_test.go — anti-replay de TOTP (RFC 6238 §5.2): TOTPLastStep /
// AdvanceTOTPStep, el UPDATE condicionado que impide colar dos veces el
// mismo time-step aunque lleguen peticiones en paralelo.
package users

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTOTPLastStepYAdvance(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if err := s.Create(ctx, "nacho", "password-larga", "admin"); err != nil {
		t.Fatalf("create: %v", err)
	}

	step, err := s.TOTPLastStep(ctx, "nacho")
	if err != nil {
		t.Fatalf("laststep inicial: %v", err)
	}
	if step != 0 {
		t.Fatalf("laststep inicial = %d, want 0", step)
	}

	advanced, err := s.AdvanceTOTPStep(ctx, "nacho", 100)
	if err != nil || !advanced {
		t.Fatalf("advance a 100: advanced=%v err=%v", advanced, err)
	}
	step, err = s.TOTPLastStep(ctx, "nacho")
	if err != nil || step != 100 {
		t.Fatalf("laststep tras avanzar = %d, err=%v, want 100", step, err)
	}

	// Repetir el MISMO step (replay): no debe avanzar.
	advanced, err = s.AdvanceTOTPStep(ctx, "nacho", 100)
	if err != nil {
		t.Fatalf("advance repetido: %v", err)
	}
	if advanced {
		t.Fatal("se aceptó un avance al mismo step ya consumido (replay)")
	}

	// Step anterior (reloj retrasado / código antiguo): tampoco avanza.
	advanced, err = s.AdvanceTOTPStep(ctx, "nacho", 99)
	if err != nil {
		t.Fatalf("advance a step anterior: %v", err)
	}
	if advanced {
		t.Fatal("se aceptó un avance a un step anterior al ya consumido")
	}

	// Step posterior: sí avanza.
	advanced, err = s.AdvanceTOTPStep(ctx, "nacho", 101)
	if err != nil || !advanced {
		t.Fatalf("advance a 101: advanced=%v err=%v", advanced, err)
	}

	// Usuario inexistente.
	if _, err := s.TOTPLastStep(ctx, "nadie"); err != ErrNotFound {
		t.Fatalf("laststep inexistente = %v, want ErrNotFound", err)
	}
}

// TestAdvanceTOTPStepConcurrente reproduce el escenario real: el mismo
// código válido llega en paralelo (atacante reenviando la petición
// capturada). El UPDATE condicionado debe dejar avanzar a UNA sola goroutine.
func TestAdvanceTOTPStepConcurrente(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	if err := s.Create(ctx, "nacho", "password-larga", "admin"); err != nil {
		t.Fatalf("create: %v", err)
	}

	const n = 20
	var wins int64
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			ok, err := s.AdvanceTOTPStep(ctx, "nacho", 500)
			if err != nil {
				t.Errorf("advance concurrente: %v", err)
				return
			}
			if ok {
				atomic.AddInt64(&wins, 1)
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("avances aceptados = %d, want exactamente 1 (el mismo código replayed no puede colar dos veces)", wins)
	}
}
