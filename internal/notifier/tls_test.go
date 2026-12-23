// tls_test.go — qué hace de verdad cada valor de SMTP_ENCRYPTION en la conexión
// (#424). Se mira el cable contra un listener local, no el nombre de la
// política: el test anterior solo comprobaba que la política tuviera nombre.
package notifier

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func listenLocal(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	_, p, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(p)
	return ln, port
}

func mailerFor(t *testing.T, port int, enc string) *Mailer {
	t.Helper()
	m, err := NewMailer(SMTP{Host: "127.0.0.1", Port: port, From: "nas@example.com",
		Encryption: enc, Timeout: 3 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// "tls" es TLS implícito: lo primero que llega al servidor es un registro de
// handshake TLS (0x16), sin esperar al saludo SMTP.
func TestEncryptionTLSIsImplicit(t *testing.T) {
	ln, port := listenLocal(t)
	first := make(chan byte, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		b := make([]byte, 1)
		if _, err := c.Read(b); err != nil {
			first <- 0
			return
		}
		first <- b[0]
	}()
	m := mailerFor(t, port, "tls")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	go func() { _ = m.client.DialWithContext(ctx) }()
	select {
	case b := <-first:
		if b != 0x16 {
			t.Fatalf("primer byte 0x%02x: el cliente no abrió con un handshake TLS (TLS implícito)", b)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("el servidor no recibió nada")
	}
}

// "starttls" es obligatorio: contra un servidor que no anuncia STARTTLS, la
// conexión falla en vez de seguir en claro.
func TestEncryptionSTARTTLSIsMandatory(t *testing.T) {
	ln, port := listenLocal(t)
	gotMail := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		r := bufio.NewReader(c)
		_, _ = c.Write([]byte("220 fake ESMTP\r\n"))
		var cmds []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				break
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			cmds = append(cmds, cmd)
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				_, _ = c.Write([]byte("250 fake\r\n")) // sin STARTTLS
			case cmd == "QUIT":
				_, _ = c.Write([]byte("221 bye\r\n"))
				gotMail <- strings.Join(cmds, ",")
				return
			default:
				_, _ = c.Write([]byte("250 ok\r\n"))
			}
		}
		gotMail <- strings.Join(cmds, ",")
	}()
	m := mailerFor(t, port, "starttls")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	err := m.client.DialWithContext(ctx)
	if err == nil {
		_ = m.client.Close()
		t.Fatal("conectó en claro contra un servidor sin STARTTLS")
	}
	if !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("err = %v, esperaba el error de STARTTLS no soportado", err)
	}
}
