package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/scheduler"
)

// #349: "Ejecutar ahora" sobre una tarea que ya corre responde 409
// already_running, el mismo contrato que la replicación, en vez de lanzar un
// segundo zpool encima del primero.
func TestRunJobEnCursoDa409(t *testing.T) {
	dir := t.TempDir()
	logFile := filepath.Join(dir, "zpool.log")
	gate := filepath.Join(dir, "soltar")
	// Mismo zpool falso que scheduler/inflight_test.go (zpoolFalso): sale con
	// gate, al desaparecer su directorio o al agotar el tope, para no
	// sobrevivir al test.
	zpool := "#!/bin/sh\necho IN >> " + logFile + "\nn=0\n" +
		"while [ ! -f " + gate + " ] && [ -d " + dir + " ] && [ $n -lt 3000 ]; do sleep 0.02; n=$((n+1)); done\nexit 0\n"
	sudo := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case \"$1\" in -*) shift;; *) break;; esac; done\nexec \"$@\"\n"
	for name, body := range map[string]string{"zpool": zpool, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() { _ = os.WriteFile(gate, nil, 0o644) })

	d, err := db.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	st := scheduler.NewStore(d)
	id, err := st.Create(context.Background(), &scheduler.Job{Tipo: "trim", Target: "ssd", Schedule: "daily@03:00", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sched: scheduler.New(st, actions.NewService(d), hub.NewHub(), nil)}

	llamar := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/jobs/"+strconv.FormatInt(id, 10)+"/run", nil)
		r.SetPathValue("id", strconv.FormatInt(id, 10))
		w := httptest.NewRecorder()
		s.runJob(w, r)
		return w
	}
	if w := llamar(); w.Code != http.StatusAccepted {
		t.Fatalf("primera llamada: HTTP %d, esperaba 202", w.Code)
	}
	limite := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(logFile)
		if strings.Contains(string(raw), "IN") {
			break
		}
		if time.Now().After(limite) {
			t.Fatal("la primera ejecución no llegó a zpool")
		}
		time.Sleep(10 * time.Millisecond)
	}

	w := llamar()
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code != http.StatusConflict || body.Error != "already_running" {
		t.Errorf("segunda llamada con la tarea en curso: HTTP %d %q, esperaba 409 already_running", w.Code, body.Error)
	}
}
