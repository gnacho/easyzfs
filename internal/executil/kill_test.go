// kill_test.go — cómo se termina un grupo de procesos (#419).
//
// En la instalación por defecto el grupo es `sudo` + el comando real como root,
// y un SIGKILL del servicio (sin privilegios) solo alcanza a sudo: el comando
// sigue vivo. Un test sin root no puede reproducir esa separación de uids, así
// que lo que se fija aquí es el contrato que la evita: el grupo recibe SIGTERM
// primero (sudo lo reenvía al comando) y solo después, a quien lo ignore,
// SIGKILL.
package executil

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// waitFile espera a que path exista con contenido, o falla.
func waitFile(t *testing.T, path string, d time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s no apareció en %s", filepath.Base(path), d)
	return ""
}

// trapScript — sh que anota "term" al recibir SIGTERM y sale; mientras, espera.
func trapScript(marker, ready string) string {
	return "trap 'echo term > " + marker + "; exit 0' TERM; echo ok > " + ready +
		"; while :; do sleep 0.05; done"
}

func TestKillGroupSendsTermFirst(t *testing.T) {
	dir := t.TempDir()
	marker, ready := filepath.Join(dir, "marker"), filepath.Join(dir, "ready")
	cmd := NewCommandDirect(context.Background(), "sh", "-c", trapScript(marker, ready))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, ready, 5*time.Second)
	if err := KillGroup(cmd.Process.Pid); err != nil {
		t.Fatalf("KillGroup: %v", err)
	}
	_ = cmd.Wait()
	if got := strings.TrimSpace(waitFile(t, marker, 2*time.Second)); got != "term" {
		t.Fatalf("marker = %q, el grupo no recibió SIGTERM", got)
	}
}

func TestKillGroupEscalatesToKill(t *testing.T) {
	old := killGrace
	killGrace = 200 * time.Millisecond
	t.Cleanup(func() { killGrace = old })

	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	cmd := NewCommandDirect(context.Background(), "sh", "-c",
		"trap '' TERM; echo ok > "+ready+"; while :; do sleep 0.05; done")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, ready, 5*time.Second)
	if err := KillGroup(cmd.Process.Pid); err != nil {
		t.Fatalf("KillGroup: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		ws, _ := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if !ws.Signaled() || ws.Signal() != syscall.SIGKILL {
			t.Fatalf("salió con %v, esperaba SIGKILL tras ignorar SIGTERM", err)
		}
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatal("el proceso que ignora SIGTERM sigue vivo tras la gracia")
	}
}

func TestKillGroupAlreadyDead(t *testing.T) {
	cmd := NewCommandDirect(context.Background(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if err := KillGroup(cmd.Process.Pid); err != os.ErrProcessDone {
		t.Fatalf("err = %v, want os.ErrProcessDone", err)
	}
}

// Cancelar el contexto de NewCommand* (longops, zpool events, zpool history)
// tiene que terminar el grupo con SIGTERM, no matar solo al líder con SIGKILL.
func TestNewCommandCancelTermsTheGroup(t *testing.T) {
	dir := t.TempDir()
	marker, ready := filepath.Join(dir, "marker"), filepath.Join(dir, "ready")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// El trap está en un HIJO del líder: solo lo ve si la señal va al grupo.
	cmd := NewCommandDirect(ctx, "sh", "-c", "sh -c \""+trapScript(marker, ready)+"\" & wait")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFile(t, ready, 5*time.Second)
	cancel()
	_ = cmd.Wait()
	if got := strings.TrimSpace(waitFile(t, marker, 3*time.Second)); got != "term" {
		t.Fatalf("marker = %q, el hijo no recibió SIGTERM al cancelar", got)
	}
}

// El timeout de Run, con el sudo falso que forkea, también empieza por SIGTERM.
func TestRunTimeoutTermsThroughSudo(t *testing.T) {
	forkingSudo(t)
	t.Cleanup(func() { SetSudoForTest(false); SetHostNSForTest(false) })
	SetHostNSForTest(false)
	SetSudoForTest(true)

	dir := t.TempDir()
	marker, ready := filepath.Join(dir, "marker"), filepath.Join(dir, "ready")
	_, err := Run(context.Background(), 700*time.Millisecond, "sh", "-c", trapScript(marker, ready))
	if err == nil {
		t.Fatal("esperaba error de timeout")
	}
	if got := strings.TrimSpace(waitFile(t, marker, 3*time.Second)); got != "term" {
		t.Fatalf("marker = %q, el comando detrás de sudo no recibió SIGTERM", got)
	}
}
