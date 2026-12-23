// vdev_err_deltas_test.go — el delta de READ/WRITE/CKSUM por dispositivo (#254).
// Lo que importa no es el acumulado, que arrastra incidentes ya resueltos
// desde el último 'zpool clear', sino si los errores están ocurriendo ahora.
package collectors

import (
	"testing"

	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

func mkDeltaCollector() *ZpoolCollector {
	return NewZpoolCollector(nil, hub.NewHub(), nil, 0, 0, 0, func() int { return 0 })
}

func errPool(name, guid string, vdevs ...model.Vdev) model.Pool {
	return model.Pool{Name: name, GUID: guid, Vdevs: vdevs}
}

func errVdev(dev string, r, w, c uint64) model.Vdev {
	return model.Vdev{Dev: dev, ReadErrors: r, WriteErrors: w, CksumErrors: c}
}

func deltasDe(v model.Vdev) [3]uint64 {
	return [3]uint64{v.ReadRecent, v.WriteRecent, v.CksumRecent}
}

// La primera pasada NO puede alertar: el acumulado que ve al arrancar es
// histórico, y tomarlo por crecimiento haría sonar una alerta en cada
// reinicio de la app por un incidente de hace dos años.
func TestVdevErrDeltas_PrimeraPasadaNoEsCrecimiento(t *testing.T) {
	c := mkDeltaCollector()
	pools := []model.Pool{errPool("tank", "g1", errVdev("sda", 12, 3, 400))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("primera pasada: deltas = %v, esperaba todo cero", got)
	}
}

func TestVdevErrDeltas_CrecimientoYEstabilidad(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{errPool("tank", "g1", errVdev("sda", 10, 0, 100))})

	// Segunda pasada: sube read y cksum, write sigue igual.
	pools := []model.Pool{errPool("tank", "g1", errVdev("sda", 14, 0, 107))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{4, 0, 7} {
		t.Errorf("deltas = %v, esperaba [4 0 7]", got)
	}

	// Tercera pasada sin cambios: nada nuevo, aunque el acumulado siga alto.
	pools = []model.Pool{errPool("tank", "g1", errVdev("sda", 14, 0, 107))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("sin cambios: deltas = %v, esperaba todo cero", got)
	}
}

// 'zpool clear' pone los contadores a cero. Bajar no es un error nuevo, y un
// uint64 restado al revés daría un número astronómico.
func TestVdevErrDeltas_ZpoolClearNoCuentaComoCrecimiento(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{errPool("tank", "g1", errVdev("sda", 50, 7, 900))})

	pools := []model.Pool{errPool("tank", "g1", errVdev("sda", 0, 0, 0))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("tras zpool clear: deltas = %v, esperaba todo cero", got)
	}

	// Y a partir de ahí se cuenta desde cero, no desde el valor viejo.
	pools = []model.Pool{errPool("tank", "g1", errVdev("sda", 2, 0, 0))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{2, 0, 0} {
		t.Errorf("tras el clear: deltas = %v, esperaba [2 0 0]", got)
	}
}

// Un pool destruido y recreado con el mismo nombre (issue #197) estrena
// contadores: si la clave fuese el nombre, heredaría los del anterior y el
// primer vistazo al pool nuevo saldría con un delta inventado.
func TestVdevErrDeltas_PoolRecreadoNoHeredaContadores(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{errPool("tank", "guid-viejo", errVdev("sda", 100, 0, 0))})

	pools := []model.Pool{errPool("tank", "guid-nuevo", errVdev("sda", 3, 0, 0))}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("pool recreado: deltas = %v, esperaba todo cero (primera vez que se ve este pool)", got)
	}
}

// Cada dispositivo lleva su propia cuenta: el disco que se degrada tiene que
// quedar señalado él solo, como en el delta de CRC (#250).
func TestVdevErrDeltas_CadaDispositivoPorSuCuenta(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{errPool("tank", "g1",
		errVdev("sda", 0, 0, 0), errVdev("sdb", 0, 0, 0), errVdev("sdc", 0, 0, 0))})

	pools := []model.Pool{errPool("tank", "g1",
		errVdev("sda", 0, 0, 0), errVdev("sdb", 0, 0, 5), errVdev("sdc", 0, 0, 0))}
	c.applyVdevErrDeltas(pools)
	for i, quiero := range [][3]uint64{{0, 0, 0}, {0, 0, 5}, {0, 0, 0}} {
		if got := deltasDe(pools[0].Vdevs[i]); got != quiero {
			t.Errorf("%s: deltas = %v, esperaba %v", pools[0].Vdevs[i].Dev, got, quiero)
		}
	}
}

// Dos pools pueden tener un dispositivo con el mismo nombre corto (un 'sda' en
// cada máquina importada, o nombres by-id que colisionan al acortarlos), y un
// disco retirado no debe quedarse en el mapa para siempre.
func TestVdevErrDeltas_AislaPoolsYPodaRetirados(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{
		errPool("tank", "g1", errVdev("sda", 10, 0, 0)),
		errPool("backup", "g2", errVdev("sda", 999, 0, 0)),
	})
	pools := []model.Pool{
		errPool("tank", "g1", errVdev("sda", 11, 0, 0)),
		errPool("backup", "g2", errVdev("sda", 999, 0, 0)),
	}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{1, 0, 0} {
		t.Errorf("tank/sda: deltas = %v, esperaba [1 0 0]", got)
	}
	if got := deltasDe(pools[1].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("backup/sda: deltas = %v, esperaba todo cero (no lo pisa tank)", got)
	}

	// Desaparece 'backup': su entrada no puede quedarse en memoria.
	c.applyVdevErrDeltas([]model.Pool{errPool("tank", "g1", errVdev("sda", 11, 0, 0))})
	if n := len(c.prevVdevErrs); n != 1 {
		t.Errorf("entradas recordadas = %d, esperaba 1 tras podar el pool que ya no está", n)
	}
	if _, ok := c.prevVdevErrs["g1/sda"]; !ok {
		t.Errorf("se ha podado la entrada equivocada: %v", c.prevVdevErrs)
	}
}

// Un pool sin GUID (la ruta de texto no lo rellena en algunas versiones) tiene
// que seguir contando, no colapsar todos los pools en una sola clave vacía.
func TestVdevErrDeltas_SinGUIDCaeAlNombre(t *testing.T) {
	c := mkDeltaCollector()
	c.applyVdevErrDeltas([]model.Pool{
		errPool("tank", "", errVdev("sda", 0, 0, 0)),
		errPool("backup", "", errVdev("sda", 0, 0, 0)),
	})
	pools := []model.Pool{
		errPool("tank", "", errVdev("sda", 4, 0, 0)),
		errPool("backup", "", errVdev("sda", 0, 0, 0)),
	}
	c.applyVdevErrDeltas(pools)
	if got := deltasDe(pools[0].Vdevs[0]); got != [3]uint64{4, 0, 0} {
		t.Errorf("tank/sda sin guid: deltas = %v, esperaba [4 0 0]", got)
	}
	if got := deltasDe(pools[1].Vdevs[0]); got != [3]uint64{0, 0, 0} {
		t.Errorf("backup/sda sin guid: deltas = %v, esperaba todo cero", got)
	}
}
