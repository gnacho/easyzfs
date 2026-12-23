package push

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// #393: con el servicio de push inalcanzable, el error de red llevaba el
// endpoint entero al log, que es justo lo que fp() quiere dejar fuera.
func TestFalloDeRedNoRegistraElEndpoint(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	endpoint := srv.URL + "/push/v2/TOKENSECRETODELDISPOSITIVO"
	srv.Close()

	d := nuevaBD(t)
	s := New(cfgConClaves(t), d, hubFalso{})
	s.sleep = func(context.Context, time.Duration) {}
	p256dh, auth := clavesSub(t)
	if err := s.Subscribe(context.Background(), "admin", endpoint, p256dh, auth, "es", "", "test"); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)
	s.Notify(context.Background(), alertaPrueba())

	if !strings.Contains(logs.String(), "falló 3 veces") {
		t.Fatalf("no se registró el fallo: %q", logs.String())
	}
	if strings.Contains(logs.String(), "TOKENSECRETODELDISPOSITIVO") {
		t.Errorf("el log lleva el endpoint: %q", logs.String())
	}
}
