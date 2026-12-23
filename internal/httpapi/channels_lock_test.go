package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"easyzfs/internal/channels"
)

// webhookGuardado — la URL del webhook según GET /api/channels.
func webhookGuardado(t *testing.T, h http.Handler, c *http.Cookie) string {
	t.Helper()
	w := doReq(t, h, c, "GET", "/api/channels", "")
	var out struct {
		Channels struct {
			Webhook struct {
				URL string `json:"url"`
			} `json:"webhook"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("GET /api/channels: %v %s", err, w.Body.String())
	}
	return out.Channels.Webhook.URL
}

// #361: un PUT del webhook sin `url` no lo borra (como el resto de canales);
// "" sí, y DELETE también.
func TestPutWebhookSinURLLoConserva(t *testing.T) {
	h, c := serverChannelsPrueba(t, channels.New(channels.Config{}))
	if w := doReq(t, h, c, "PUT", "/api/channels/webhook", `{"url":"https://hooks.example.com/x"}`); w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if w := doReq(t, h, c, "PUT", "/api/channels/webhook", `{}`); w.Code != http.StatusOK {
		t.Fatalf("PUT {}: %d %s", w.Code, w.Body.String())
	}
	if got := webhookGuardado(t, h, c); got != "https://hooks.example.com/x" {
		t.Fatalf("PUT {} cambió el webhook: %q", got)
	}
	if w := doReq(t, h, c, "PUT", "/api/channels/webhook", `{"url":""}`); w.Code != http.StatusOK {
		t.Fatalf("PUT url vacía: %d %s", w.Code, w.Body.String())
	}
	if got := webhookGuardado(t, h, c); got != "" {
		t.Fatalf(`PUT {"url":""} no lo borró: %q`, got)
	}
}

// #361: PUT /api/settings y PUT del webhook a la vez. Los dos guardan el
// objeto de ajustes ENTERO: sin candado, el de ajustes cargaba el webhook
// viejo y lo volvía a escribir encima del nuevo.
func TestAjustesYWebhookALaVezNoSePisan(t *testing.T) {
	h, c := serverChannelsPrueba(t, channels.New(channels.Config{}))
	raw, err := json.Marshal(ajustesValidos())
	if err != nil {
		t.Fatal(err)
	}
	perdidas := 0
	for i := 0; i < 40; i++ {
		resetRateGuard()
		url := fmt.Sprintf("https://hooks.example.com/%d", i)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			codes[0] = doReq(t, h, c, "PUT", "/api/channels/webhook", `{"url":"`+url+`"}`).Code
		}()
		go func() {
			defer wg.Done()
			codes[1] = doReq(t, h, c, "PUT", "/api/settings", string(raw)).Code
		}()
		wg.Wait()
		if codes[0] != http.StatusOK || codes[1] != http.StatusNoContent {
			t.Fatalf("ronda %d: webhook %d, ajustes %d", i, codes[0], codes[1])
		}
		if got := webhookGuardado(t, h, c); got != url {
			perdidas++
		}
	}
	if perdidas > 0 {
		t.Fatalf("%d/40 rondas perdieron el webhook recién guardado", perdidas)
	}
}

// #361: dos canales distintos a la vez. Cada PUT guarda la config de canales
// ENTERA; sin candado, uno de los dos cambios se perdía.
func TestDosCanalesALaVezNoSePisan(t *testing.T) {
	ch := channels.New(channels.Config{})
	h, c := serverChannelsPrueba(t, ch)
	perdidas := 0
	for i := 0; i < 40; i++ {
		resetRateGuard()
		ntfy := fmt.Sprintf("https://ntfy.example.com/t%d", i)
		gotify := fmt.Sprintf("https://gotify.example.com/%d", i)
		var wg sync.WaitGroup
		codes := make([]int, 2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			codes[0] = doReq(t, h, c, "PUT", "/api/channels/ntfy", `{"url":"`+ntfy+`"}`).Code
		}()
		go func() {
			defer wg.Done()
			codes[1] = doReq(t, h, c, "PUT", "/api/channels/gotify", `{"url":"`+gotify+`","token":"tok"}`).Code
		}()
		wg.Wait()
		if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
			t.Fatalf("ronda %d: ntfy %d, gotify %d", i, codes[0], codes[1])
		}
		cfg := ch.Config()
		if !strings.EqualFold(cfg.NtfyURL, ntfy) || cfg.GotifyURL != gotify {
			perdidas++
		}
	}
	if perdidas > 0 {
		t.Fatalf("%d/40 rondas perdieron uno de los dos canales", perdidas)
	}
}
