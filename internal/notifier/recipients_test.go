// recipients_test.go — a quién va dirigido el aviso (#322).
//
// Lo que no puede volver a pasar: los destinatarios se añadían en un bucle con
// msg.To(d), y Msg.To FIJA la lista (AddTo es la que añade), así que de tres
// direcciones solo quedaba la última. Ningún llamante mandaba más de una, de
// modo que no se perdía nada todavía: la firma decía lista, el cuerpo guardaba
// una, y el día que alguien agrupara destinatarios los demás dejarían de
// recibir sin un error ni una línea de registro.
package notifier

import (
	"strings"
	"testing"
	"time"
)

func mailerDePrueba(t *testing.T, testTo string) *Mailer {
	t.Helper()
	m, err := NewMailer(SMTP{
		Host: "smtp.example.com", From: "easyzfs@example.com",
		Port: 587, Timeout: 10 * time.Second, TestTo: testTo,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func destinatariosDe(t *testing.T, m *Mailer, to []string) []string {
	t.Helper()
	msg, err := m.compose(to, "es", Alert{Level: "warn", Source: "pool", Target: "tank"}, "Aviso", "Resumen")
	if err != nil {
		t.Fatalf("compose(%v): %v", to, err)
	}
	r, err := msg.GetRecipients()
	if err != nil {
		t.Fatalf("GetRecipients: %v", err)
	}
	limpios := make([]string, 0, len(r))
	for _, d := range r {
		limpios = append(limpios, strings.Trim(d, "<>"))
	}
	return limpios
}

func TestVanTodosLosDestinatariosNoSoloElUltimo(t *testing.T) {
	m := mailerDePrueba(t, "")
	quiero := []string{"a@example.com", "b@example.com", "c@example.com"}
	got := destinatariosDe(t, m, quiero)
	if len(got) != len(quiero) {
		t.Fatalf("de %d destinatarios quedaron %d (%v): el bucle con msg.To solo conservaba el último",
			len(quiero), len(got), got)
	}
	for i := range quiero {
		if got[i] != quiero[i] {
			t.Errorf("destinatario %d = %q, esperaba %q", i, got[i], quiero[i])
		}
	}
}

func TestUnDestinatarioInvalidoNoSeLlevaALosValidos(t *testing.T) {
	m := mailerDePrueba(t, "")
	got := destinatariosDe(t, m, []string{"a@example.com", "esto no es un correo", "c@example.com"})
	if len(got) != 2 {
		t.Errorf("quedaron %v, esperaba las dos direcciones válidas", got)
	}
}

// Sin ningún destinatario utilizable no se manda nada: antes se conectaba al
// servidor con un mensaje sin To, y el error que subía hablaba de eso en lugar
// de la dirección que estaba mal.
func TestSinDestinatariosValidosNoSeComponeMensaje(t *testing.T) {
	m := mailerDePrueba(t, "")
	for _, caso := range [][]string{
		{},
		{"esto no es un correo"},
		{"", "   "},
	} {
		_, err := m.compose(caso, "es", Alert{Level: "crit"}, "Aviso", "Resumen")
		if err == nil {
			t.Errorf("compose(%v) no dio error", caso)
			continue
		}
		if !strings.Contains(err.Error(), "destinatario") {
			t.Errorf("compose(%v): el error no habla del destinatario: %v", caso, err)
		}
	}
}

// Con SMTP_TEST_TO todo va a esa dirección y solo a esa, pase lo que pase con
// la lista real: es la válvula para probar el correo sin molestar a nadie.
func TestConTestToVaSoloAEsaDireccion(t *testing.T) {
	m := mailerDePrueba(t, "pruebas@example.com")
	got := destinatariosDe(t, m, []string{"a@example.com", "b@example.com"})
	if len(got) != 1 || got[0] != "pruebas@example.com" {
		t.Errorf("destinatarios = %v, esperaba solo pruebas@example.com", got)
	}
	msg, err := m.compose([]string{"a@example.com"}, "es", Alert{Level: "warn"}, "Aviso", "Resumen")
	if err != nil {
		t.Fatal(err)
	}
	if asunto := msg.GetGenHeader("Subject"); len(asunto) == 0 || !strings.HasPrefix(asunto[0], "[TEST] ") {
		t.Errorf("asunto = %v, esperaba el prefijo [TEST]", asunto)
	}
}
