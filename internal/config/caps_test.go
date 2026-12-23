// caps_test.go — ninguna variable que acabe en una multiplicación de
// time.Duration puede salir negativa (#329).
//
// Lo que no puede volver a pasar: EASYZFS_ZPOOL_INTERVAL=9223372037 daba
// -2562047h47m16s, y time.NewTicker con eso revienta el proceso entero con
// "non-positive interval for NewTicker". Sin ningún recover en el programa se
// lleva por delante la API, la UI, las alertas y el resto de colectores, y con
// Restart=on-failure y la variable aún puesta, systemd lo reinicia directo al
// mismo panic para siempre.
package config

import (
	"math"
	"reflect"
	"testing"
	"time"
)

// duraciones — los campos de Config que son una cantidad de tiempo, con la
// variable de entorno que los fija. Si se añade una nueva hay que meterla
// aquí; el test de abajo comprueba que la lista no se queda corta.
var duraciones = map[string]string{
	"SensorsInterval":    "EASYZFS_SENSORS_INTERVAL",
	"WebhookTimeout":     "WEBHOOK_TIMEOUT",
	"SMTPTimeout":        "SMTP_TIMEOUT",
	"ZpoolInterval":      "EASYZFS_ZPOOL_INTERVAL",
	"ZpoolAlertInterval": "EASYZFS_ZPOOL_ALERT_INTERVAL",
	"ZpoolIdleInterval":  "EASYZFS_ZPOOL_IDLE_INTERVAL",
	"PoolMissingAfter":   "EASYZFS_POOL_MISSING_AFTER",
}

// valorDe saca por reflexión el campo de duración de una Config ya cargada.
func valorDe(t *testing.T, c *Config, campo string) time.Duration {
	t.Helper()
	v := reflect.ValueOf(c).Elem().FieldByName(campo)
	if !v.IsValid() {
		t.Fatalf("Config no tiene el campo %s; la lista de este test está desfasada", campo)
	}
	return time.Duration(v.Int())
}

func TestNingunaDuracionSaleNegativa(t *testing.T) {
	// 9223372037 es el primer valor que desborda, 10000000000 va más allá, y
	// 9223372036 es el mayor que NO desborda pero deja un intervalo de 2,5
	// millones de horas: no volver a sondear jamás, en silencio.
	for _, bruto := range []string{"9223372037", "10000000000", "9223372036", "99999999999999999999"} {
		for campo, env := range duraciones {
			t.Setenv(env, bruto)
			d := valorDe(t, Load(), campo)
			if d <= 0 {
				t.Errorf("%s=%s deja %s en %v: time.NewTicker con eso revienta el proceso",
					env, bruto, campo, d)
			}
			// El propio tope se comprueba DIVIDIENDO, no multiplicando: con
			// maxSegundos*time.Second escrito tal cual, subir el tope hasta
			// desbordar lo caza el compilador, y un gate que solo rompe la
			// compilación no demuestra que haya un test que lo pille.
			if maxSegundos > math.MaxInt64/int64(time.Second) {
				t.Fatalf("maxSegundos=%d: multiplicado por time.Second desborda el int64, "+
					"así que el tope no protege de nada", maxSegundos)
			}
			// Pasa por una variable para que la multiplicación NO sea una
			// constante: escrita como constante, el compilador la rechaza y el
			// gate que sube el tope pasaría a ser un fallo de compilación en
			// vez de un test que caza.
			seg := maxSegundos
			tope := time.Duration(seg) * time.Second
			if d > tope {
				t.Errorf("%s=%s deja %s en %v, por encima del tope de %v: el colector "+
					"no volvería a sondear nunca", env, bruto, campo, d, tope)
			}
		}
	}
}

// Un valor razonable tiene que seguir llegando intacto: el tope no puede
// convertirse en "se ignora lo que configure el admin".
func TestLosValoresRazonablesSeRespetan(t *testing.T) {
	for campo, env := range duraciones {
		t.Setenv(env, "900")
		if d := valorDe(t, Load(), campo); d != 900*time.Second {
			t.Errorf("%s=900 deja %s en %v, esperaba 15m0s", env, campo, d)
		}
	}
}

// La lista de arriba tiene que cubrir TODOS los campos time.Duration de Config:
// añadir uno nuevo con envInt a secas es exactamente cómo apareció este fallo,
// con envIntMax ya escrito y seis líneas fuera de él.
func TestLaListaCubreTodasLasDuraciones(t *testing.T) {
	tipo := reflect.TypeOf(Config{})
	for i := range tipo.NumField() {
		f := tipo.Field(i)
		if f.Type != reflect.TypeOf(time.Duration(0)) {
			continue
		}
		if _, ok := duraciones[f.Name]; !ok {
			t.Errorf("Config.%s es una duración y no está en la lista de este test: "+
				"si viene de una variable de entorno, comprueba que use envIntMax", f.Name)
		}
	}
}
