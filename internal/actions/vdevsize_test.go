// vdevsize_test.go — columnas de 'zpool list -Hp -v' (issue #281). El parseo
// vivía dentro de la función que ejecuta zpool, así que no había forma de
// probarlo y nadie vio que con -H las líneas de vdev llevan un tabulador
// delante: VdevSize devolvía 0 para cualquier disco y la guarda de "el disco
// nuevo no puede ser más pequeño" nunca se disparó.
package actions

import "testing"

// Salida REAL de un pool en producción (zfs-2.4.4-pve1), capturada con
// 'zpool list -Hp -v -o name,size TheZBox'. Cada línea de vdev empieza por un
// tabulador; solo la del pool empieza por su nombre.
const listTheZBox = "TheZBox\t47983374630912\n" +
	"\traidz1-0\t47983374630912\n" +
	"\tata-ST12000NM0127_ZJV28A7R\t12001328758784\n" +
	"\twwn-0x5000c500b543f1f8-part1\t11999190712320\n" +
	"\twwn-0x5000c500b443ecc7\t12000128139264\n" +
	"\twwn-0x5000c500b4f7d3c4\t12000128139264\n"

func TestVdevSizeFromList(t *testing.T) {
	for _, c := range []struct {
		dev    string
		quiero uint64
	}{
		{"ata-ST12000NM0127_ZJV28A7R", 12001328758784},
		{"wwn-0x5000c500b543f1f8-part1", 11999190712320},
		{"wwn-0x5000c500b443ecc7", 12000128139264},
		{"wwn-0x5000c500b4f7d3c4", 12000128139264},
	} {
		if got := vdevSizeFromList(listTheZBox, c.dev); got != c.quiero {
			t.Errorf("vdevSizeFromList(%q) = %d, esperaba %d", c.dev, got, c.quiero)
		}
	}
}

// El contenedor no es una hoja: devolver su tamaño (el del pool entero) haría
// que la guarda comparase un disco contra la suma de todos.
func TestVdevSizeFromListIgnoraContenedores(t *testing.T) {
	for _, c := range []string{"raidz1-0", "mirror-0", "spare-1", "replacing-0", "draid2:4d:6c:1s-0"} {
		if got := vdevSizeFromList(listTheZBox, c); got != 0 {
			t.Errorf("vdevSizeFromList(%q) = %d, esperaba 0 (es un contenedor)", c, got)
		}
	}
}

// La línea del pool se descarta: si no, un pool llamado como un disco
// respondería con el tamaño del pool entero y la guarda dejaría pasar
// cualquier reemplazo.
func TestVdevSizeFromListIgnoraLaLineaDelPool(t *testing.T) {
	if got := vdevSizeFromList(listTheZBox, "TheZBox"); got != 0 {
		t.Errorf("vdevSizeFromList(\"TheZBox\") = %d, esperaba 0 (es la línea del pool)", got)
	}
	// Un pool que se llama igual que uno de sus discos.
	out := "sda\t12001339219968\n\tsda\t12001328758784\n"
	if got := vdevSizeFromList(out, "sda"); got != 12001328758784 {
		t.Errorf("= %d, esperaba el tamaño del VDEV (12001328758784), no el del pool", got)
	}
}

// Un disco que no está en el pool no inventa un tamaño: 0 significa "no sé".
func TestVdevSizeFromListDesconocido(t *testing.T) {
	if got := vdevSizeFromList(listTheZBox, "sdz"); got != 0 {
		t.Errorf("vdevSizeFromList(\"sdz\") = %d, esperaba 0", got)
	}
}

// Pool de un solo disco y pool con rutas absolutas, que es como quedan los
// vdev añadidos por /dev/...
func TestVdevSizeFromListFormasSueltas(t *testing.T) {
	unDisco := "rpool\t1998251100160\n\tnvme-eui.0025385691b18648-part3\t1998251100160\n"
	if got := vdevSizeFromList(unDisco, "nvme-eui.0025385691b18648-part3"); got != 1998251100160 {
		t.Errorf("pool de un disco = %d, esperaba 1998251100160", got)
	}
	conRuta := "tank\t500107862016\n\tmirror-0\t500107862016\n\t/dev/sdb\t500107862016\n"
	if got := vdevSizeFromList(conRuta, "sdb"); got != 500107862016 {
		t.Errorf("vdev con ruta absoluta = %d, esperaba 500107862016", got)
	}
	if got := vdevSizeFromList(conRuta, "/dev/sdb"); got != 500107862016 {
		t.Errorf("vdev pedido con ruta = %d, esperaba 500107862016", got)
	}
}

// Entradas que no deben romper ni inventar nada.
func TestVdevSizeFromListBasura(t *testing.T) {
	for _, mala := range []string{"", "\n\n", "TheZBox\t123", "\t\t", "\tsolo-nombre"} {
		if got := vdevSizeFromList(mala, "sda"); got != 0 {
			t.Errorf("vdevSizeFromList(%q) = %d, esperaba 0", mala, got)
		}
	}
}
