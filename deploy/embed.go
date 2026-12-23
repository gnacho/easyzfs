// Package deploy lleva dentro del binario los helpers root y los scripts de
// despliegue, para que la versión que corre y los ficheros privilegiados que
// usa no puedan separarse.
//
// Antes no existía ninguna relación entre las dos cosas: la release publica
// `bin/easyzfs_linux_*` y `checksums.txt`, el updater reemplaza el binario y
// nada más, y `install.sh` descargaba los helpers de la rama `main`. Un host
// instalado hace meses corría un binario al día contra un `easyzfs-sysd` de la
// versión que hubiera cuando se instaló, y cada arreglo del helper se quedaba
// en el repositorio (#290).
package deploy

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"sort"
)

//go:embed easyzfs-sysd
var sysdHelper []byte

//go:embed easyzfs-hostns
var hostnsHelper []byte

//go:embed easyzfs-apply.sh
var applyScript []byte

//go:embed easyzfs-update-weekly.sh
var weeklyScript []byte

// Helper — un fichero privilegiado que acompaña al binario.
type Helper struct {
	Name string // nombre en deploy/
	Path string // dónde lo instala deploy/install.sh
	Mode uint32 // permisos
	Data []byte // contenido empotrado
}

// SHA256 — hash del contenido empotrado, en hexadecimal.
func (h Helper) SHA256() string {
	sum := sha256.Sum256(h.Data)
	return hex.EncodeToString(sum[:])
}

// helpers — catálogo. Las rutas son las de install.sh y viven AQUÍ para que los
// scripts no tengan que repetirlas: un helper que se instala en un sitio y se
// busca en otro es otra forma del mismo problema.
//
// La lista es deliberadamente corta. easyzfs.sudoers y easyzfs.service se
// quedan fuera: un sudoers mal escrito deja al servicio sin su única vía de
// escritura privilegiada, y reescribir una unidad de systemd por debajo del
// administrador pisa lo que haya ajustado a mano. Esos dos siguen siendo cosa
// de install.sh, que es un acto consciente.
var helpers = []Helper{
	{Name: "easyzfs-sysd", Path: "/usr/local/libexec/easyzfs-sysd", Mode: 0o755, Data: sysdHelper},
	{Name: "easyzfs-hostns", Path: "/usr/local/libexec/easyzfs-hostns", Mode: 0o755, Data: hostnsHelper},
	{Name: "easyzfs-apply.sh", Path: "/opt/easyzfs/easyzfs-apply.sh", Mode: 0o755, Data: applyScript},
	// El del auto-update semanal entra también: es el único helper que se
	// ejecuta solo, sin que nadie pulse nada, y era el único que no se
	// actualizaba nunca. Como sync_helpers solo toca lo que ya está instalado
	// en su sitio, en los hosts que tienen el semanal desactivado no aparece
	// (install.sh lo borra al desactivarlo) y aquí no se repone (#316).
	{Name: "easyzfs-update-weekly.sh", Path: "/opt/easyzfs/easyzfs-update-weekly.sh", Mode: 0o755, Data: weeklyScript},
}

// Helpers — el catálogo, ordenado por nombre.
func Helpers() []Helper {
	out := make([]Helper, len(helpers))
	copy(out, helpers)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ByName — un helper por su nombre en deploy/.
func ByName(name string) (Helper, bool) {
	for _, h := range helpers {
		if h.Name == name {
			return h, true
		}
	}
	return Helper{}, false
}
