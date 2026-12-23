package alerts

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"easyzfs/internal/notifier"
)

// #362: applyMailer (httpapi) llama a SetEmail cada vez que un admin guarda o
// borra el canal email, y eso pasa mientras los colectores lanzan alertas.
// Con -race, antes: DATA RACE entre SetEmail y la lectura en RaiseKind.
func TestReconfigurarElEmailConAlertasEnVueloNoEsUnaCarrera(t *testing.T) {
	a, closeDB := newTestAlerter(t)
	defer closeDB()
	// Un usuario con email, para que notifyEmail llegue a enviar.
	if _, err := a.db.Exec(`INSERT INTO users(user, pass_hash, role, email) VALUES ('admin', 'x', 'admin', 'admin@example.com')`); err != nil {
		t.Fatal(err)
	}
	// Puerto 1 en loopback: la conexión se rechaza en el acto, el envío
	// falla rápido y el test no depende de ningún servidor.
	m, err := notifier.NewMailer(notifier.SMTP{
		Host: "127.0.0.1", Port: 1, From: "easyzfs@example.com",
		Encryption: "none", Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			a.SetEmail(m)
			a.SetEmail(nil)
		}
		a.SetEmail(m)
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			a.RaiseKind(context.Background(), "warn", fmt.Sprintf("disk.sd%d", i), "",
				"temperatura alta", "disk_temp", map[string]any{"dev": "sda"})
		}
	}()
	wg.Wait()
	// Las goroutines de notifyEmail siguen vivas un momento: con -race,
	// también tienen que leer el mailer sin carrera.
	time.Sleep(300 * time.Millisecond)
}
