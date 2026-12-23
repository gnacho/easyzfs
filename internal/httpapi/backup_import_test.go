package httpapi

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/auth"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/settings"
	"easyzfs/internal/users"
)

// servidorImport — servidor con la BD en un fichero conocido (cfg.DBPath),
// que es lo que la importación sustituye.
func servidorImport(t *testing.T) (http.Handler, *http.Cookie, *sql.DB, string) {
	t.Helper()
	resetRateGuard()
	t.Cleanup(resetRateGuard)
	dbPath := filepath.Join(t.TempDir(), "app.db")
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	us := users.NewStore(d)
	if err := us.Bootstrap(context.Background(), "adminpass-largo"); err != nil {
		t.Fatal(err)
	}
	am := auth.NewManager(d, []byte("secreto-de-prueba-32-bytes-xxxxxxxx"), false)
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(Deps{
		Cfg: &config.Config{DBPath: dbPath}, DB: d, Auth: am, Users: us, Settings: st,
		Actions: actions.NewService(d),
	})
	cookie, err := am.CreateSession(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	return srv.Handler(), cookie, d, dbPath
}

func subirBackup(t *testing.T, h http.Handler, cookie *http.Cookie, contenido []byte) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/api/backup/import", strings.NewReader(string(contenido)))
	r.Header.Set("Content-Type", "application/octet-stream")
	r.AddCookie(cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// salidas — sustituye exitProcess y avisa por el canal cuando se llama.
func salidas(t *testing.T) chan int {
	t.Helper()
	ch := make(chan int, 1)
	prev := exitProcess
	exitProcess = func(c int) { ch <- c }
	t.Cleanup(func() { exitProcess = prev })
	return ch
}

// #384: un .db que no es de EasyZFS se rechaza ANTES del swap. Antes se
// instalaba y el arranque moría en Migrate, con el servicio caído.
func TestImportarUnaBaseAjenaSeRechazaSinTocarLaActual(t *testing.T) {
	h, cookie, _, dbPath := servidorImport(t)
	exits := salidas(t)

	ajena := filepath.Join(t.TempDir(), "notas.db")
	d, err := sql.Open("sqlite", "file:"+ajena)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`CREATE TABLE notes(id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes VALUES(1,'x')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	contenido, err := os.ReadFile(ajena)
	if err != nil {
		t.Fatal(err)
	}

	w := subirBackup(t, h, cookie, contenido)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_backup") {
		t.Fatalf("importar una base ajena: %d %s, esperaba 400 invalid_backup", w.Code, w.Body.String())
	}
	if _, err := os.Stat(dbPath + ".import"); !os.IsNotExist(err) {
		t.Errorf("quedó el temporal %s.import (err=%v)", dbPath, err)
	}
	select {
	case c := <-exits:
		t.Fatalf("el proceso salió (%d): se hizo el swap igualmente", c)
	case <-time.After(800 * time.Millisecond):
	}
	if _, err := os.Stat(dbPath + ".pre-import"); !os.IsNotExist(err) {
		t.Errorf("se movió la BD actual a .pre-import (err=%v)", err)
	}
}

// La comprobación nueva no debe rechazar una copia de verdad.
func TestImportarUnaCopiaDeEasyZFSSigueFuncionando(t *testing.T) {
	h, cookie, d, dbPath := servidorImport(t)
	exits := salidas(t)

	copia := filepath.Join(t.TempDir(), "copia.db")
	if _, err := d.Exec(`VACUUM INTO ?`, copia); err != nil {
		t.Fatal(err)
	}
	contenido, err := os.ReadFile(copia)
	if err != nil {
		t.Fatal(err)
	}
	if w := subirBackup(t, h, cookie, contenido); w.Code != http.StatusAccepted {
		t.Fatalf("importar una copia real: %d %s, esperaba 202", w.Code, w.Body.String())
	}
	select {
	case c := <-exits:
		if c != importExitCode {
			t.Fatalf("salió con %d, esperaba %d", c, importExitCode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no llegó a hacer el swap")
	}
	if _, err := os.Stat(dbPath + ".pre-import"); err != nil {
		t.Errorf("no se conservó la BD anterior: %v", err)
	}
}
