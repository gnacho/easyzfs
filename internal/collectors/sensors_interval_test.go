// sensors_interval_test.go — el ritmo de los sensores se puede configurar (#328).
//
// Por qué importa, de la documentación del kernel (hwmon/drivetemp):
//
//	"Reading the drive temperature may reset the spin down timer on some
//	drives... A known workaround is to read the drive temperature at intervals
//	larger than twice the spin-down time. Otherwise affected drives will never
//	spin down."
//
// Con el ritmo clavado en 30 s, en un disco afectado EasyZFS no retrasaba el
// spindown: lo hacía imposible, para que una gráfica que nadie mira tuviera un
// punto cada medio minuto.
package collectors

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/config"
	"easyzfs/internal/db"
	"easyzfs/internal/hub"
	"easyzfs/internal/settings"
)

func TestElRitmoDeSensoresSeRespeta(t *testing.T) {
	for _, d := range []time.Duration{time.Hour, 90 * time.Minute, 6 * time.Hour} {
		if got := NewSensorsCollector(nil, d).interval; got != d {
			t.Errorf("pedido %v, quedó %v: quien use spindown no puede subirlo", d, got)
		}
	}
}

// Un intervalo no positivo cae al valor por defecto en vez de llegar a
// time.NewTicker, que con cero o negativo revienta el proceso entero - no hay
// ningún recover en el programa (#329).
func TestUnRitmoNoPositivoCaeAlPorDefecto(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second, -time.Hour} {
		got := NewSensorsCollector(nil, d).interval
		if got != sensorsInterval {
			t.Errorf("con %v quedó %v, esperaba el valor por defecto %v", d, got, sensorsInterval)
		}
		if got <= 0 {
			t.Errorf("con %v quedó %v: time.NewTicker con eso mata el proceso", d, got)
		}
	}
}

// Y el ritmo configurado es el que usa el BUCLE, no solo un campo guardado.
//
// Se mide con el contador de fallos que el colector ya lleva: apuntando la raíz
// de hwmon a un directorio que no existe, cada ciclo suma uno, así que 'fails'
// cuenta vueltas del bucle. Con el ritmo en 10 ms salen decenas en 300 ms; con
// el ritmo clavado en los 30 s de antes saldría exactamente una.
func TestElBucleUsaElRitmoConfigurado(t *testing.T) {
	anterior := sysClassHwmon
	sysClassHwmon = filepath.Join(t.TempDir(), "no-existe")
	t.Cleanup(func() { sysClassHwmon = anterior })

	c := NewSensorsCollector(hub.NewHub(), 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	hecho := make(chan struct{})
	go func() { c.Run(ctx); close(hecho) }()
	select {
	case <-hecho: // el cierre del canal ordena la lectura de c.fails de abajo
	case <-time.After(3 * time.Second):
		t.Fatal("Run() no respetó la cancelación del contexto")
	}
	if c.fails < 5 {
		t.Errorf("en 300 ms con el ritmo en 10 ms solo dio %d vueltas: el bucle no está "+
			"usando el intervalo configurado", c.fails)
	}
}

// Y el valor configurado tiene que LLEGAR desde la configuración hasta el
// colector. La variable de entorno, el campo de Config y el colector son tres
// sitios distintos, y que los dos primeros estén bien no dice nada del cable
// que los une: es el mismo patrón de decisión repartida de #312, #316, #318,
// #320, #324, #326 y #329. Lo dijo un gate que, cortando ese cable, no cazaba.
func TestLaConfiguracionLlegaAlColectorDeSensores(t *testing.T) {
	d, err := db.Open(t.TempDir() + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := db.Migrate(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	h := hub.NewHub()
	st, err := settings.NewStore(d)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{SensorsInterval: 97 * time.Minute}
	_, cols := Build(cfg, d, h, alerts.New(d, h, st))

	for _, c := range cols {
		if sc, ok := c.(*SensorsCollector); ok {
			if sc.interval != 97*time.Minute {
				t.Errorf("Build dejó el colector de sensores en %v, no en los 97m de la "+
					"configuración: EASYZFS_SENSORS_INTERVAL no llegaría a ninguna parte",
					sc.interval)
			}
			return
		}
	}
	t.Fatal("Build no devolvió ningún SensorsCollector")
}
