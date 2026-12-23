package push

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// #371: el endpoint lo elige cualquier usuario autenticado. Un servicio
// "push" que responde 307 hacia un servicio de la LAN no puede conseguir que
// EasyZFS repita allí el POST.
func TestUnPushQueRedirigeNoLlegaAlDestinoDeLaRedireccion(t *testing.T) {
	var internas atomic.Int32
	interno := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internas.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer interno.Close()
	var externas atomic.Int32
	externo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		externas.Add(1)
		http.Redirect(w, r, interno.URL+"/api/webhook/abrir-garaje", http.StatusTemporaryRedirect)
	}))
	defer externo.Close()

	s := New(cfgConClaves(t), nuevaBD(t), hubFalso{})
	p256dh, auth := clavesSub(t)
	if err := s.Subscribe(context.Background(), "admin", externo.URL+"/push/x", p256dh, auth, "es", "", "t"); err != nil {
		t.Fatal(err)
	}
	s.Notify(context.Background(), alertaPrueba())

	if externas.Load() != 1 {
		t.Fatalf("peticiones al endpoint suscrito = %d, esperaba 1", externas.Load())
	}
	if n := internas.Load(); n != 0 {
		t.Errorf("el POST siguió la redirección: %d peticiones al servicio interno", n)
	}
}
