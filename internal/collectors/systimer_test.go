// systimer_test.go — formato de next_run/last_run de los timers de systemd
// (issue #286). Los valores de estos tests NO están inventados: salen de
// `systemctl list-timers --all --output=json` de dos máquinas reales, systemd
// 262 y systemd 257, porque el bug anterior venía justo de suponer un formato
// que ninguna versión emite.
package collectors

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Captura literal de systemd 262. Los cuatro campos temporales son números;
// `left` es el MISMO valor que `next`, que es por lo que no se usa.
const timersJSON262 = `[{"next":1798014455771175,"left":1798014455771175,"last":1798010855769883,"passed":609551300,"unit":"snapper-cleanup.timer","activates":"snapper-cleanup.service"},` +
	`{"next":1798018354443613,"left":1798018354443613,"last":1797909564503006,"passed":0,"unit":"man-db.timer","activates":"man-db.service"}]`

// Captura literal de systemd 257 (Debian 13).
const timersJSON257 = `[{"next":1798014287431022,"left":1798014287431022,"last":1798013387429763,"passed":3026185408391,"unit":"oom-watchdog.timer","activates":"oom-watchdog.service"},` +
	`{"next":1798023574900613,"left":1798023574900613,"last":1797917280387295,"passed":2930078365923,"unit":"apt-daily.timer","activates":"apt-daily.service"}]`

// El contrato dice RFC3339 UTC, y el front parsea con `new Date()`, que
// reancla a la zona del navegador cualquier fecha sin offset. Lo que se
// comprueba aquí es justo que el offset viaja.
func TestSysdTimeEsRFC3339UTC(t *testing.T) {
	// 1798014455771175 µs = 2026-12-23T08:27:35Z.
	got := sysdTime(json.RawMessage("1798014455771175"))
	const want = "2026-12-23T08:27:35Z"
	if got != want {
		t.Fatalf("sysdTime = %q, quería %q", got, want)
	}
	if _, err := time.Parse(time.RFC3339, got); err != nil {
		t.Errorf("%q no es RFC3339: %v", got, err)
	}
}

// La zona horaria del SERVIDOR no puede alterar el instante publicado: es un
// instante absoluto, no una hora de pared. Antes sí lo alteraba, y con el
// servidor en UTC y el navegador en Madrid un timer pendiente para dentro de
// 42 minutos se pintaba como "hace 18 min".
func TestSysdTimeNoDependeDelTZDelServidor(t *testing.T) {
	// Cada zona va en un proceso hijo con TZ en el entorno: Go la lee al
	// arrancar. Reasignar time.Local aquí era una carrera con cualquier
	// goroutine viva del paquete que llamase a time.Now() (#402).
	if os.Getenv(envHijoTZ) != "" {
		fmt.Println(marcaTZ + sysdTime(json.RawMessage("1798014455771175")))
		return
	}
	var primero string
	for _, tz := range []string{"UTC", "Europe/Madrid", "America/New_York", "Australia/Sydney"} {
		if _, err := time.LoadLocation(tz); err != nil {
			t.Skipf("sin tzdata para %s: %v", tz, err)
		}
		cmd := exec.Command(os.Args[0], "-test.run=^TestSysdTimeNoDependeDelTZDelServidor$", "-test.count=1")
		cmd.Env = append(os.Environ(), "TZ="+tz, envHijoTZ+"=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("TZ=%s: %v\n%s", tz, err, out)
		}
		var got string
		for _, l := range strings.Split(string(out), "\n") {
			if v, ok := strings.CutPrefix(l, marcaTZ); ok {
				got = v
			}
		}
		if got == "" {
			t.Fatalf("TZ=%s: el hijo no devolvió resultado\n%s", tz, out)
		}
		if primero == "" {
			primero = got
		} else if got != primero {
			t.Errorf("TZ=%s da %q y antes daba %q: el instante depende del reloj del servidor", tz, got, primero)
		}
	}
	if primero != "2026-12-23T08:27:35Z" {
		t.Errorf("%q, quería 2026-12-23T08:27:35Z", primero)
	}
}

const (
	envHijoTZ = "EASYZFS_TEST_HIJO_TZ"
	marcaTZ   = "SYSDTIME="
)

// Un timer que no se ha disparado nunca, o que no tiene próxima ejecución,
// viene como `null` (TABLE_EMPTY → json_variant_new_null). Eso es "no se sabe",
// que el contrato representa como cadena vacía, no como el epoch de 1970.
func TestSysdTimeAusente(t *testing.T) {
	for _, raw := range []string{"null", "0", "", "-1"} {
		if got := sysdTime(json.RawMessage(raw)); got != "" {
			t.Errorf("sysdTime(%q) = %q, quería cadena vacía", raw, got)
		}
	}
}

// Ningún systemd manda estos campos como string. Si alguno lo hiciera, el
// valor sería el texto localizado de systemd ("mié 2026-12-24 06:12:00 CET"),
// que `new Date()` no sabe parsear: medido INVALID en V8. Se descarta en vez de
// reenviarlo como si fuera una fecha.
func TestSysdTimeDescartaTexto(t *testing.T) {
	for _, raw := range []string{`"Wed 2026-12-24 06:12:00 CET"`, `"n/a"`, `"-"`} {
		if got := sysdTime(json.RawMessage(raw)); got != "" {
			t.Errorf("sysdTime(%s) = %q, quería cadena vacía", raw, got)
		}
	}
}

// La salida real de las dos máquinas tiene que entrar entera en la estructura:
// un error de tipo en un solo elemento tumba el Unmarshal del array completo y
// la vista Tareas se quedaría sin ningún timer.
func TestSysdTimerJSONCapturasReales(t *testing.T) {
	for nombre, data := range map[string]string{"systemd 262": timersJSON262, "systemd 257": timersJSON257} {
		t.Run(nombre, func(t *testing.T) {
			var raw []sysdTimerJSON
			if err := json.Unmarshal([]byte(data), &raw); err != nil {
				t.Fatalf("no parsea la salida real: %v", err)
			}
			if len(raw) != 2 {
				t.Fatalf("%d timers, quería 2", len(raw))
			}
			for _, r := range raw {
				if r.Unit == "" || r.Activates == "" {
					t.Errorf("unit/activates vacíos: %+v", r)
				}
				for campo, v := range map[string]string{"next": sysdTime(r.Next), "last": sysdTime(r.Last)} {
					if _, err := time.Parse(time.RFC3339, v); err != nil {
						t.Errorf("%s de %s = %q, no es RFC3339: %v", campo, r.Unit, v, err)
					}
					if !strings.HasSuffix(v, "Z") {
						t.Errorf("%s de %s = %q, no está en UTC", campo, r.Unit, v)
					}
				}
			}
		})
	}
}

// `activates` puede faltar: TABLE_EMPTY sale como `null`, y un null en un
// campo string es un no-op en Go, no un error. Si eso fuera un error de tipo,
// el array entero dejaría de parsear.
func TestSysdTimerJSONActivatesNull(t *testing.T) {
	var raw []sysdTimerJSON
	const data = `[{"next":1798014455771175,"last":null,"unit":"huerfano.timer","activates":null}]`
	if err := json.Unmarshal([]byte(data), &raw); err != nil {
		t.Fatalf("activates null tumba el parseo: %v", err)
	}
	if len(raw) != 1 || raw[0].Unit != "huerfano.timer" || raw[0].Activates != "" {
		t.Fatalf("%+v", raw)
	}
	if got := sysdTime(raw[0].Last); got != "" {
		t.Errorf("last = %q, quería vacío (nunca disparado)", got)
	}
}
