package model

import (
	"regexp"
	"strings"
)

// reContainerVdevName — nombre de vdev CONTENEDOR. Anclado a propósito: sin
// vdev_type (la vía de texto de 'zpool status' no lo trae) es lo único que
// separa un contenedor de un disco cuya etiqueta contenga 'mirror', 'raidz' o
// 'spare'. Una partición llamada 'mirror-de-fotos' no es un contenedor.
var reContainerVdevName = regexp.MustCompile(
	`^(anymirror|mirror|raidz[123]?|draid[123]?(:\d+[dcs])*|spare|replacing)(-\d+)?$`)

// IsContainerVdevName dice si el nombre es el de un vdev contenedor
// ('raidz2-0', 'mirror-0', 'spare-1') y no el de un disco. Vive aquí, y no en
// el colector, porque las acciones también tienen que descartarlos: en
// 'zpool list -H -v' los contenedores y las hojas salen con la MISMA sangría
// (un solo tabulador), así que el nombre es lo único que los distingue.
func IsContainerVdevName(name string) bool {
	return reContainerVdevName.MatchString(name)
}

// ClonePools devuelve copias independientes de los pools, incluidos los slices
// de dentro.
//
// Los PoolProvider publican su caché con `copy(out, c.pools)` bajo el candado y
// devuelven el resultado, pero `copy` es superficial: copia cada struct Pool y
// con él el *slice header* de Vdevs, así que todos los que llamen comparten el
// array de vdevs del colector. Dos lectores que escriban ahí (el stitching de
// temperaturas lo hacía) corren una carrera entre ellos y además dejan el valor
// pegado en la caché del colector para siempre. Issue #239.
func ClonePools(src []Pool) []Pool {
	out := make([]Pool, len(src))
	copy(out, src)
	for i := range out {
		if out[i].Vdevs != nil {
			out[i].Vdevs = append([]Vdev(nil), src[i].Vdevs...)
		}
		if out[i].RaidzVdevs != nil {
			out[i].RaidzVdevs = append([]string(nil), src[i].RaidzVdevs...)
		}
	}
	return out
}

// AttachVdevTemps anota en cada vdev la temperatura del disco físico que lo
// respalda. Muta `pools`, así que solo vale sobre algo que ya sea propiedad de
// quien llama (lo que devuelve ClonePools); con la copia superficial de antes
// esto escribía en la caché del colector.
//
// Vivía copiado en httpapi y en mcp. Una sola versión para que el próximo
// consumidor no reinvente la mutación.
func AttachVdevTemps(pools []Pool, disks []Disk) {
	if len(pools) == 0 || len(disks) == 0 {
		return
	}
	temps := make(map[string]float64, len(disks)*2)
	for _, d := range disks {
		if d.TempC == nil {
			continue
		}
		temps[d.Dev] = *d.TempC
		if d.ByID != "" {
			temps[d.ByID] = *d.TempC
		}
	}
	if len(temps) == 0 {
		return
	}
	for i := range pools {
		for j := range pools[i].Vdevs {
			key := VdevKey(pools[i].Vdevs[j].Path)
			if key == "" {
				key = VdevKey(pools[i].Vdevs[j].Dev)
			}
			if t, ok := temps[key]; ok {
				pools[i].Vdevs[j].TempC = t
			}
		}
	}
}

// VdevKey normaliza el nombre de un vdev al del disco físico: quita el prefijo
// de ruta y el sufijo de partición ("/dev/sdb1" -> "sdb").
func VdevKey(v string) string {
	v = strings.TrimPrefix(v, "/dev/")
	v = strings.TrimPrefix(v, "disk/by-id/")
	return StripPart(v)
}

// StripPart quita el sufijo de partición: sdb1 -> sdb, nvme0n1p2 -> nvme0n1.
func StripPart(dev string) string {
	// estilo <base>p<N> (nvme, mmcblk, loop…)
	if i := strings.LastIndex(dev, "p"); i > 0 && allDigits(dev[i+1:]) && !allDigits(dev[:i]) {
		return dev[:i]
	}
	// estilo sdX<N>/vdX<N>/hdX<N>: letra(s) + dígitos finales
	for _, pre := range []string{"xvd", "sd", "vd", "hd"} {
		if strings.HasPrefix(dev, pre) {
			rest := dev[len(pre):]
			j := len(rest)
			for j > 0 && rest[j-1] >= '0' && rest[j-1] <= '9' {
				j--
			}
			if j < len(rest) && j > 0 {
				return pre + rest[:j]
			}
			return dev
		}
	}
	return dev
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
