// unit_zfs_order_test.go — la unidad tiene que arrancar DESPUÉS de ZFS (#326).
//
// Arrancar antes de que exista /dev/zfs deja a 'zpool events' sin con quién
// hablar, y el colector de eventos se queda sin la vía de alertas de ZFS hasta
// la siguiente vez que alguien reinicie el servicio.
//
// Y se comprueba en los DOS sitios a propósito: la unidad que de verdad se
// instala la escribe install.sh en un heredoc, mientras deploy/easyzfs.service
// es la copia de referencia del repositorio. Arreglar solo una no cambia nada
// en una instalación real.
package deploy

import (
	"os"
	"strings"
	"testing"
)

// unidadDeInstall extrae del heredoc de install.sh el bloque de la unidad
// principal de easyzfs (la que lleva su Description).
func unidadDeInstall(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("install.sh")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "Description=EasyZFS")
	if i < 0 {
		t.Fatal("install.sh: no se encontró la unidad principal de easyzfs")
	}
	ini := strings.LastIndex(src[:i], "[Unit]")
	if ini < 0 {
		t.Fatal("install.sh: la unidad no empieza por [Unit]")
	}
	fin := strings.Index(src[ini:], "[Service]")
	if fin < 0 {
		t.Fatal("install.sh: la unidad no tiene sección [Service]")
	}
	return src[ini : ini+fin]
}

// directivas devuelve las líneas con contenido de la unidad, sin comentarios:
// un After= comentado no ordena nada, y un test que busque el texto a secas se
// lo traga (lo dijo un gate que no cazaba al comentar la línea).
func directivas(unidad string) []string {
	out := []string{}
	for _, l := range strings.Split(unidad, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, ";") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// esperaAZFS — alguna directiva After= nombra a zfs.target.
func esperaAZFS(unidad string) bool {
	for _, l := range directivas(unidad) {
		if strings.HasPrefix(l, "After=") && strings.Contains(l, "zfs.target") {
			return true
		}
	}
	return false
}

func TestLaUnidadArrancaDespuesDeZFS(t *testing.T) {
	ref, err := os.ReadFile("easyzfs.service")
	if err != nil {
		t.Fatal(err)
	}
	for nombre, texto := range map[string]string{
		"la unidad que instala install.sh": unidadDeInstall(t),
		"deploy/easyzfs.service":           string(ref),
	} {
		if !esperaAZFS(texto) {
			t.Errorf("%s no espera a ZFS: sin un After= con zfs.target, 'zpool events' "+
				"puede arrancar antes de que exista /dev/zfs", nombre)
		}
		// Esperar a ZFS no puede convertirse en exigirlo: un host sin ZFS
		// (demo, contenedor) tiene que arrancar igual.
		for _, prohibido := range []string{"Wants=", "Requires=", "BindsTo="} {
			for _, l := range directivas(texto) {
				if strings.HasPrefix(l, prohibido) && strings.Contains(l, "zfs") {
					t.Errorf("%s declara %q: en un host sin ZFS la app no arrancaría", nombre, l)
				}
			}
		}
	}
}
