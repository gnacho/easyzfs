// events_scanner_test.go — un scanner que se rinde no puede colgar el
// seguidor de eventos para siempre (#333).
//
// Medido antes del arreglo, con una sonda aparte y con este mismo stub:
//
//	scanner terminado: lineas=0 err=bufio.Scanner: token too long
//	RESULTADO: DEADLOCK - Wait() sigue bloqueado tras 8 s con el scanner muerto
//
// bufio.Scanner abandona DEFINITIVAMENTE ante una línea mayor que su búfer. Al
// volver de scanEvents el proceso sigue vivo y escribiendo; llamar a Wait() sin
// drenar la tubería la llena, el proceso se queda en write() y Wait() espera a
// alguien que ya no puede terminar. Como el único corte posible era cancelar el
// contexto -o sea, apagar el servicio-, las alertas por eventos de ZFS
// desaparecían durante toda la vida del proceso sin una línea en el journal.
package collectors

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/executil"
)

// zpoolQueEscupeUnaLineaGigante — un 'zpool' en el PATH que emite una línea de
// 2 MB (por encima del máximo de 1 MB del scanner) y después sigue escribiendo
// sin parar, que es lo que hace falta para llenar la tubería.
func zpoolQueEscupeUnaLineaGigante(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	stub := "#!/bin/sh\n" +
		"head -c 2000000 /dev/zero | tr '\\0' 'x'\n" +
		"printf '\\n'\n" +
		"while true; do printf 'relleno-para-llenar-la-tuberia\\n'; done\n"
	if err := os.WriteFile(filepath.Join(dir, "zpool"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	sudoOriginal := executil.SudoEnabled()
	executil.SetSudoForTest(false)
	executil.SetHostNSForTest(false)
	t.Cleanup(func() { executil.SetSudoForTest(sudoOriginal) })
}

func TestUnaLineaGiganteNoCuelgaElSeguidor(t *testing.T) {
	zpoolQueEscupeUnaLineaGigante(t)
	c := NewEventsCollector(nil)

	// El contexto se da MUY largo a propósito: si fuera él quien desbloquea el
	// seguidor, el test pasaría sin probar nada. Quien tiene que volver es
	// follow() por su cuenta.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	hecho := make(chan error, 1)
	go func() { hecho <- c.follow(ctx) }()

	select {
	case <-hecho:
	case <-time.After(15 * time.Second):
		t.Fatal("follow() sigue bloqueado 15 s después: el scanner se rindió, nadie drena " +
			"la tubería y Wait() espera a un proceso que no puede terminar")
	}
}

// Y la causa, aislada: el scanner tiene que CONTAR que se ha rendido. Mientras
// scanEvents devolvía void, el error existía dentro y no salía de ahí.
func TestScanEventsDevuelveElErrorDelScanner(t *testing.T) {
	gigante := strings.Repeat("x", 2_000_000) + "\n"
	bloques := 0
	err := scanEvents(strings.NewReader(gigante), func(string) { bloques++ })
	if err == nil {
		t.Fatal("una línea de 2 MB no devolvió error: quien llama no puede saber que el " +
			"scanner se rindió y acabará esperando a un proceso vivo")
	}
	if !strings.Contains(err.Error(), bufio.ErrTooLong.Error()) {
		t.Errorf("error inesperado: %v", err)
	}
	if bloques != 0 {
		t.Errorf("entregó %d bloques de una línea que no pudo leer", bloques)
	}
}

// Una salida normal sigue sin devolver error: el arreglo no puede convertir el
// final limpio del proceso en un fallo que dispare el aviso del ritmo (#326).
func TestUnaSalidaNormalNoDevuelveError(t *testing.T) {
	if err := scanEvents(strings.NewReader(blkIOError+"\n"), func(string) {}); err != nil {
		t.Errorf("una salida normal devolvió error: %v", err)
	}
}
