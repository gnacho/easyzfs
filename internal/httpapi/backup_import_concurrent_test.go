package httpapi

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// copiaValida — VACUUM INTO de la BD del servidor con una marca propia, para
// distinguir después qué copia acabó instalada.
func copiaValida(t *testing.T, exec func(string, ...any) error, marca string) []byte {
	t.Helper()
	if err := exec(`INSERT INTO audit_log(ts, actor, action, target, detail, confirmed) VALUES(datetime('now'), 'test', 'marca', ?, '{}', 0)`, marca); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), marca+".db")
	if err := exec(`VACUUM INTO ?`, p); err != nil {
		t.Fatal(err)
	}
	if err := exec(`DELETE FROM audit_log WHERE target = ?`, marca); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// #338: dos importaciones solapadas. A se queda a medio subir; B sube entera,
// se verifica y gana. Al terminar A debe recibir 409 y lo instalado tiene que
// ser EXACTAMENTE lo que se verificó de B. Antes las dos escribían en
// app.db.import: B truncaba lo de A (o al revés) y se instalaba un fichero a
// medio escribir.
func TestDosImportacionesSolapadasSoloGanaUnaYSeInstalaLaVerificada(t *testing.T) {
	h, cookie, d, dbPath := servidorImport(t)
	exits := salidas(t)
	exec := func(q string, a ...any) error { _, err := d.Exec(q, a...); return err }

	copiaA := copiaValida(t, exec, "copia-A")
	copiaB := copiaValida(t, exec, "copia-B")

	// A: la mitad ahora, el resto cuando B ya haya ganado.
	pr, pw := io.Pipe()
	resA := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest("POST", "/api/backup/import", pr)
		r.Header.Set("Content-Type", "application/octet-stream")
		r.AddCookie(cookie)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		resA <- w
	}()
	mitad := len(copiaA) / 2
	if _, err := pw.Write(copiaA[:mitad]); err != nil {
		t.Fatal(err)
	}

	if w := subirBackup(t, h, cookie, copiaB); w.Code != http.StatusAccepted {
		t.Fatalf("B: %d %s, esperaba 202", w.Code, w.Body.String())
	}

	go func() {
		_, _ = pw.Write(copiaA[mitad:])
		pw.Close()
	}()
	select {
	case w := <-resA:
		if w.Code != http.StatusConflict {
			t.Fatalf("A: %d %s, esperaba 409 (ya había una importación aceptada)", w.Code, w.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("A no respondió")
	}

	select {
	case <-exits:
	case <-time.After(3 * time.Second):
		t.Fatal("no llegó a hacer el swap")
	}
	instalada, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(instalada, copiaB) {
		t.Fatalf("la BD instalada no es la copia B verificada (%d bytes, B tiene %d)", len(instalada), len(copiaB))
	}
	restos, _ := filepath.Glob(dbPath + ".import*")
	if len(restos) != 0 {
		t.Errorf("quedaron temporales de importación: %v", restos)
	}
}

// Una importación ya aceptada rechaza las siguientes de entrada, sin
// recibir el cuerpo entero.
func TestImportarConOtraYaAceptadaDa409(t *testing.T) {
	h, cookie, d, _ := servidorImport(t)
	exits := salidas(t)
	exec := func(q string, a ...any) error { _, err := d.Exec(q, a...); return err }
	copia := copiaValida(t, exec, "copia")

	if w := subirBackup(t, h, cookie, copia); w.Code != http.StatusAccepted {
		t.Fatalf("primera: %d %s, esperaba 202", w.Code, w.Body.String())
	}
	if w := subirBackup(t, h, cookie, copia); w.Code != http.StatusConflict {
		t.Fatalf("segunda: %d %s, esperaba 409", w.Code, w.Body.String())
	}
	// Esperar al swap de la primera: si el test acaba antes, Cleanup devuelve
	// el os.Exit de verdad y la goroutine tumbaría el binario de tests.
	select {
	case <-exits:
	case <-time.After(3 * time.Second):
		t.Fatal("no llegó a hacer el swap")
	}
}
