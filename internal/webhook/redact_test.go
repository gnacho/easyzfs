package webhook

import (
	"bytes"
	"log"
	"os"
	"strings"
	"testing"
	"time"
)

// #393: con el receptor caído, el error de transporte llevaba la URL entera
// (la credencial en Slack/Discord) a la DLQ y al journal.
func TestErrorDeTransporteNoGuardaLaURL(t *testing.T) {
	const secreto = "XXXXsecretoXXXX"
	url := deadAddr(t) + "/services/T000/B000/" + secreto + "?token=" + secreto
	n, cleanup := newTestNotifier(t, url, Config{Timeout: time.Second, Retries: 0})
	defer cleanup()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	n.sendWithRetry(ev(31))

	var reason string
	if err := n.db.QueryRow("SELECT error FROM webhook_events WHERE event_id='31'").Scan(&reason); err != nil {
		t.Fatalf("no llegó a la DLQ: %v", err)
	}
	if strings.Contains(reason, secreto) {
		t.Errorf("la DLQ guarda el secreto: %q", reason)
	}
	if !strings.Contains(reason, "127.0.0.1") {
		t.Errorf("la razón ya no dice a qué host se intentó: %q", reason)
	}
	if strings.Contains(logs.String(), secreto) {
		t.Errorf("el log lleva el secreto: %q", logs.String())
	}
}

func TestRedactURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://hooks.slack.com/services/T/B/x": "https://hooks.slack.com/***",
		"https://n.example.com:8443":             "https://n.example.com:8443",
		"https://n.example.com?k=s":              "https://n.example.com/***",
		"https://u:p@n.example.com":              "https://n.example.com/***",
		"no es una url":                          "***",
	} {
		if got := redactURL(in); got != want {
			t.Errorf("redactURL(%q) = %q, esperaba %q", in, got, want)
		}
	}
}
