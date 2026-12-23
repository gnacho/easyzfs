// mounted.go — qué discos FÍSICOS tiene el sistema en uso (algo montado o swap
// activo). Se lee del kernel, no de lsblk, por dos razones medidas (#284):
//
//   - La columna MOUNTPOINTS no existe antes de util-linux 2.37 (junio de 2021).
//     Una columna desconocida no degrada, aborta: `return EXIT_FAILURE` en
//     misc-utils/lsblk.c. En Debian 11 / Proxmox VE 7 (2.36.1) y Ubuntu 20.04
//     (2.34) la llamada entera fallaba y el mapa se quedaba vacío, que es
//     indistinguible de "no hay nada montado".
//   - lsblk pone el punto de montaje en la fila del dispositivo que está
//     montado DE VERDAD. Con LVM, LUKS o md esa fila es el dispositivo mapeado
//     ('pve-root'), cuyo nombre no se parece al del disco de debajo, así que
//     ninguna versión de lsblk marcaba el disco. Es la instalación por defecto
//     de Proxmox sobre ext4: root y swap son volúmenes lógicos del disco de
//     arranque.
//
// El kernel sí publica la relación: el campo 3 de /proc/self/mountinfo es el
// major:minor del dispositivo montado, y /sys/class/block/<dev> tiene o bien
// 'partition' (y entonces el disco es su directorio padre en el árbol de
// devices) o bien 'slaves/' con los dispositivos sobre los que está construido.
// Es el mismo mecanismo con el que lsblk dibuja su árbol.
package httpapi

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Rutas de /proc y /sys. Son variables para poder apuntarlas a un árbol de
// prueba: sin eso esto solo se podría comprobar en la máquina que lo ejecuta.
var (
	procMountinfo = "/proc/self/mountinfo"
	procSwaps     = "/proc/swaps"
	sysClassBlock = "/sys/class/block"
	sysFsBtrfs    = "/sys/fs/btrfs"
)

// maxSlaveDepth — tope de la bajada por slaves/. Una pila real (LUKS sobre LVM
// sobre md sobre particiones) no pasa de cuatro o cinco; el tope está para que
// un ciclo en sysfs no cuelgue la petición, no porque se espere llegar ahí.
const maxSlaveDepth = 8

// mountedDiskSet — discos físicos con alguna partición montada o swap activo,
// por su nombre de kernel ('sda', 'nvme0n1').
//
// Devuelve error si no se puede leer la tabla de montajes. El error importa:
// quien lo llama usa esto para decidir si un disco está libre, y "no he podido
// mirar" no es lo mismo que "no hay nada". Antes esa diferencia se perdía.
func mountedDiskSet() (map[string]bool, error) {
	mi, err := os.ReadFile(procMountinfo)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", procMountinfo, err)
	}
	idx, err := blockIndex()
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, mm := range mountinfoMajMin(string(mi)) {
		// Sin nodo de bloque no hay disco detrás: tmpfs, devtmpfs, overlay y
		// los datasets de ZFS tienen major 0 y no aparecen en sysfs. Los pools
		// de ZFS los cruza poolForDisk por otro camino.
		for _, d := range disksBehind(idx.byMajMin[mm], 0) {
			out[d] = true
		}
	}
	// Btrfs (#391) no pone su dispositivo en el major:minor sino uno anónimo
	// (0:NN), así que por ahí no se ve el disco. Sí sale en la fuente del
	// montaje, y para los miembros de un btrfs multidispositivo, que no salen
	// en ningún sitio de mountinfo, está /sys/fs/btrfs/<uuid>/devices (existe
	// solo mientras el sistema de ficheros está montado).
	for _, src := range mountinfoSources(string(mi)) {
		for _, d := range disksBehind(idx.resolveDevPath(src), 0) {
			out[d] = true
		}
	}
	if members, err := filepath.Glob(filepath.Join(sysFsBtrfs, "*", "devices", "*")); err == nil {
		for _, m := range members {
			for _, d := range disksBehind(idx.resolve(filepath.Base(m)), 0) {
				out[d] = true
			}
		}
	}
	// El swap no está montado, así que no sale en mountinfo. Un fichero de
	// swap sí: vive en un sistema de ficheros que ya está en la lista.
	if b, err := os.ReadFile(procSwaps); err == nil {
		for _, name := range swapBlockNames(string(b)) {
			for _, d := range disksBehind(idx.resolve(name), 0) {
				out[d] = true
			}
		}
	}
	return out, nil
}

// blockDevIndex — índice de /sys/class/block, leído una vez por consulta.
type blockDevIndex struct {
	byMajMin map[string]string // "8:2" -> "sda2"
	byDMName map[string]string // "pve-swap" -> "dm-1"
}

// resolve — nombre de kernel del dispositivo a partir de lo que diga /proc. Un
// /dev/mapper/pve-swap llega aquí como 'pve-swap', que no es un nodo de sysfs:
// el nombre de dm vive en /sys/class/block/dm-N/dm/name.
func (i blockDevIndex) resolve(name string) string {
	if name == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(sysClassBlock, name)); err == nil {
		return name
	}
	return i.byDMName[name]
}

// resolveDevPath — como resolve, para una ruta /dev/... de mountinfo. Si el
// nombre no es un nodo conocido (p. ej. /dev/disk/by-id/...), se sigue el
// enlace.
func (i blockDevIndex) resolveDevPath(p string) string {
	if n := i.resolve(filepath.Base(p)); n != "" {
		return n
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return i.resolve(filepath.Base(real))
	}
	return ""
}

func blockIndex() (blockDevIndex, error) {
	idx := blockDevIndex{byMajMin: map[string]string{}, byDMName: map[string]string{}}
	ents, err := os.ReadDir(sysClassBlock)
	if err != nil {
		return idx, fmt.Errorf("%s: %w", sysClassBlock, err)
	}
	for _, e := range ents {
		name := e.Name()
		if b, err := os.ReadFile(filepath.Join(sysClassBlock, name, "dev")); err == nil {
			idx.byMajMin[strings.TrimSpace(string(b))] = name
		}
		if b, err := os.ReadFile(filepath.Join(sysClassBlock, name, "dm", "name")); err == nil {
			idx.byDMName[strings.TrimSpace(string(b))] = name
		}
	}
	return idx, nil
}

// disksBehind — discos físicos que hay debajo de un dispositivo de bloque.
// Devuelve varios a propósito: un volumen lógico puede estar repartido entre
// discos, y entonces están en uso todos.
func disksBehind(name string, depth int) []string {
	if name == "" || depth > maxSlaveDepth {
		return nil
	}
	dir := filepath.Join(sysClassBlock, name)
	// Construido sobre otros dispositivos (LVM, LUKS, md): bajar a ellos. Las
	// particiones no tienen slaves/, así que este caso no las pisa.
	if ents, err := os.ReadDir(filepath.Join(dir, "slaves")); err == nil && len(ents) > 0 {
		var out []string
		for _, e := range ents {
			out = append(out, disksBehind(e.Name(), depth+1)...)
		}
		return out
	}
	// Partición: en el árbol de devices cuelga de su disco, así que el disco es
	// el directorio padre del destino del enlace.
	if _, err := os.Stat(filepath.Join(dir, "partition")); err == nil {
		real, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil
		}
		parent := filepath.Base(filepath.Dir(real))
		if parent == "" || parent == "." || parent == string(filepath.Separator) || parent == "block" {
			return nil
		}
		return []string{parent}
	}
	// Disco entero.
	return []string{name}
}

// mountinfoMajMin — los major:minor de /proc/self/mountinfo.
//
// Formato (Documentation/filesystems/proc.rst): los seis primeros campos son
// fijos y el tercero es el major:minor del dispositivo. Detrás vienen campos
// opcionales en número variable y un ' - ' de separación, por eso solo se usa
// un índice bajo y fijo. Los puntos de montaje con espacios vienen escapados
// como \040, así que partir por espacios es seguro.
func mountinfoMajMin(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		out = append(out, f[2])
	}
	return out
}

// mountinfoSources — fuentes de montaje que son rutas de /dev. Van detrás del
// separador ' - ': tipo de sistema de ficheros y luego la fuente.
func mountinfoSources(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		_, rest, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) >= 2 && strings.HasPrefix(f[1], "/dev/") {
			out = append(out, f[1])
		}
	}
	return out
}

// swapBlockNames — nombres de dispositivo de /proc/swaps. Un fichero de swap se
// ignora: no es un dispositivo, y el sistema de ficheros que lo contiene ya
// está en mountinfo.
func swapBlockNames(content string) []string {
	var out []string
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		// La cabecera es 'Filename Type Size Used Priority'.
		if len(f) < 2 || f[0] == "Filename" {
			continue
		}
		if !strings.HasPrefix(f[0], "/dev/") {
			continue
		}
		out = append(out, filepath.Base(f[0]))
	}
	return out
}
