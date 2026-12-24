package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Una alerta que entra en la cola mientras el tick está enviando las
// anteriores no se borra sin enviar: el vaciado solo llega hasta la última
// fila leída (#219).
func TestLoEncoladoDuranteElEnvioNoSePierde(t *testing.T) {
	d := nuevaBD(t)
	ctx := context.Background()
	insertado := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !insertado {
			insertado = true
			if _, err := d.Exec(`INSERT INTO notification_queue(user_id, tipo, severity, datos_json) VALUES ('admin','pool_status','warn','{}')`); err != nil {
				t.Errorf("insert durante el envío: %v", err)
			}
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	s := New(cfgConClaves(t), d, hubFalso{})
	p256dh, auth := clavesSub(t)
	if err := s.Subscribe(ctx, "admin", srv.URL+"/push/x", p256dh, auth, "es", "", "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.enqueue(ctx, "admin", alertaPrueba()); err != nil {
		t.Fatal(err)
	}
	s.drainUser(ctx, "admin")
	var n int
	if err := d.QueryRow("SELECT COUNT(*) FROM notification_queue WHERE user_id='admin'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if !insertado || n != 1 {
		t.Fatalf("insertado=%v, en cola=%d; esperaba 1 (la que entró durante el envío)", insertado, n)
	}
}
