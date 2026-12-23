// mounted_test.go — detección de discos en uso (issue #284). Antes esto no se
// podía probar: salía de un `lsblk` con una columna que no existe en media
// distribución, y el error se tragaba en silencio. Ahora el árbol de sysfs y
// los dos ficheros de /proc se pueden apuntar a un fixture.
package httpapi

import (
	"os"
	"path/filepath"
	"testing"
)

// sysfsFalso — réplica del trozo de /sys/class/block que importa, con la forma
// REAL: cada entrada es un enlace al árbol de devices (de ahí sale el disco de
// una partición), las particiones tienen 'partition' y los dispositivos
// mapeados tienen 'slaves/' y 'dm/name'.
//
// Modela la instalación por defecto de Proxmox sobre ext4: sda1 BIOS boot,
// sda2 /boot/efi, sda3 es el PV de LVM y encima van pve-root y pve-swap.
// Además sdb entero (un disco de datos montado directamente) y sdc libre.
func sysfsFalso(t *testing.T) string {
	t.Helper()
	raiz := t.TempDir()
	devices := filepath.Join(raiz, "devices", "block")
	class := filepath.Join(raiz, "class", "block")
	if err := os.MkdirAll(class, 0o755); err != nil {
		t.Fatal(err)
	}

	// disco <- sus particiones, tal y como cuelgan en el árbol de devices.
	disco := func(name, majmin string, parts map[string]string) {
		d := filepath.Join(devices, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		escribe(t, filepath.Join(d, "dev"), majmin)
		enlaza(t, class, name, d)
		for p, mm := range parts {
			pd := filepath.Join(d, p)
			if err := os.MkdirAll(pd, 0o755); err != nil {
				t.Fatal(err)
			}
			escribe(t, filepath.Join(pd, "dev"), mm)
			escribe(t, filepath.Join(pd, "partition"), "3")
			enlaza(t, class, p, pd)
		}
	}
	// dispositivo mapeado: 'slaves/<x>' por cada cosa sobre la que se apoya.
	mapeado := func(name, majmin, dmName string, slaves ...string) {
		d := filepath.Join(devices, name)
		if err := os.MkdirAll(filepath.Join(d, "dm"), 0o755); err != nil {
			t.Fatal(err)
		}
		escribe(t, filepath.Join(d, "dev"), majmin)
		escribe(t, filepath.Join(d, "dm", "name"), dmName)
		for _, sl := range slaves {
			if err := os.MkdirAll(filepath.Join(d, "slaves", sl), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		enlaza(t, class, name, d)
	}

	disco("sda", "8:0", map[string]string{"sda1": "8:1", "sda2": "8:2", "sda3": "8:3"})
	disco("sdb", "8:16", nil)
	disco("sdc", "8:32", nil)
	mapeado("dm-0", "252:0", "pve-root", "sda3")
	mapeado("dm-1", "252:1", "pve-swap", "sda3")
	// LUKS encima del volumen lógico: dos saltos hasta el disco.
	mapeado("dm-2", "252:2", "cryptdata", "dm-0")

	t.Cleanup(apunta(t, raiz))
	return raiz
}

func escribe(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func enlaza(t *testing.T, class, name, destino string) {
	t.Helper()
	rel, err := filepath.Rel(class, destino)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, filepath.Join(class, name)); err != nil {
		t.Fatal(err)
	}
}

// apunta — redirige las rutas de /proc y /sys al fixture y devuelve la función
// que las restaura.
func apunta(t *testing.T, raiz string) func() {
	t.Helper()
	oc, om, os_, ob := sysClassBlock, procMountinfo, procSwaps, sysFsBtrfs
	sysClassBlock = filepath.Join(raiz, "class", "block")
	procMountinfo = filepath.Join(raiz, "mountinfo")
	procSwaps = filepath.Join(raiz, "swaps")
	sysFsBtrfs = filepath.Join(raiz, "fs", "btrfs")
	return func() { sysClassBlock, procMountinfo, procSwaps, sysFsBtrfs = oc, om, os_, ob }
}

func pon(t *testing.T, mountinfo, swaps string) {
	t.Helper()
	if err := os.WriteFile(procMountinfo, []byte(mountinfo), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(procSwaps, []byte(swaps), 0o644); err != nil {
		t.Fatal(err)
	}
}

const cabeceraSwaps = "Filename\t\t\t\tType\t\tSize\t\tUsed\t\tPriority\n"

// El caso que no veía NINGUNA versión de lsblk: / sobre un volumen lógico. El
// disco está en uso aunque el nombre del dispositivo montado ('pve-root') no
// se parezca a 'sda'.
func TestMountedDiskSetLVM(t *testing.T) {
	sysfsFalso(t)
	pon(t, "25 1 252:0 / / rw,relatime shared:1 - ext4 /dev/mapper/pve-root rw\n"+
		"31 25 8:2 / /boot/efi rw,relatime shared:5 - vfat /dev/sda2 rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sda"] {
		t.Error("sda no marcado: el disco de arranque se ofrecería como libre")
	}
	if m["sdb"] || m["sdc"] {
		t.Errorf("discos libres marcados en uso: %v", m)
	}
}

// Sistemas de ficheros sin dispositivo de bloque detrás (major 0): tmpfs,
// overlay y los datasets de ZFS. No marcan ningún disco.
func TestMountedDiskSetPseudoFS(t *testing.T) {
	sysfsFalso(t)
	pon(t, "33 2 0:29 / / rw,relatime shared:1 - zfs rpool/ROOT/pve-1 rw,xattr\n"+
		"44 40 0:28 / /dev/shm rw,nosuid shared:3 - tmpfs tmpfs rw\n"+
		"45 40 0:9 / /dev rw,nosuid shared:2 - devtmpfs devtmpfs rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 0 {
		t.Errorf("%v: nada de esto tiene un disco detrás", m)
	}
}

// Partición suelta y disco entero sin tabla de particiones.
func TestMountedDiskSetParticionYDiscoEntero(t *testing.T) {
	sysfsFalso(t)
	pon(t, "31 25 8:1 / /mnt/uno rw,relatime shared:5 - ext4 /dev/sda1 rw\n"+
		"32 25 8:16 / /mnt/dos rw,relatime shared:6 - xfs /dev/sdb rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sda"] || !m["sdb"] {
		t.Errorf("%v, esperaba sda (por su partición) y sdb (entero)", m)
	}
	if m["sdc"] {
		t.Error("sdc marcado sin estar montado")
	}
}

// El swap no está montado y no sale en mountinfo: hay que mirar /proc/swaps.
// Y llega por tres caminos distintos.
func TestMountedDiskSetSwap(t *testing.T) {
	for nombre, swaps := range map[string]string{
		"nodo dm":           cabeceraSwaps + "/dev/dm-1                               partition\t8388604\t0\t-2\n",
		"nombre de mapper":  cabeceraSwaps + "/dev/mapper/pve-swap                    partition\t8388604\t0\t-2\n",
		"particion directa": cabeceraSwaps + "/dev/sda3                               partition\t8388604\t0\t-2\n",
	} {
		t.Run(nombre, func(t *testing.T) {
			sysfsFalso(t)
			pon(t, "", swaps)
			m, err := mountedDiskSet()
			if err != nil {
				t.Fatal(err)
			}
			if !m["sda"] {
				t.Errorf("%v: el disco con el swap activo no está marcado", m)
			}
		})
	}
}

// Un FICHERO de swap no es un dispositivo: no marca nada por sí mismo (el
// sistema de ficheros que lo contiene ya sale en mountinfo).
func TestMountedDiskSetFicheroDeSwap(t *testing.T) {
	// El segundo es el que importa: un fichero de swap puede LLAMARSE como un
	// disco, y entonces mirar solo el nombre marcaría un disco que no tiene
	// nada que ver. Por eso se exige el prefijo /dev/ antes de resolverlo.
	for _, swaps := range []string{
		cabeceraSwaps + "/swap/swapfile                          file\t8388604\t0\t-2\n",
		cabeceraSwaps + "/var/lib/swap/sda                       file\t8388604\t0\t-2\n",
	} {
		sysfsFalso(t)
		pon(t, "", swaps)
		m, err := mountedDiskSet()
		if err != nil {
			t.Fatal(err)
		}
		if len(m) != 0 {
			t.Errorf("%v: un fichero de swap no marca discos (%q)", m, swaps)
		}
	}
}

// Pila de dos saltos (LUKS sobre volumen lógico): se baja hasta el disco.
func TestMountedDiskSetPilaAnidada(t *testing.T) {
	sysfsFalso(t)
	pon(t, "40 25 252:2 / /datos rw,relatime shared:9 - ext4 /dev/mapper/cryptdata rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sda"] {
		t.Errorf("%v, esperaba sda a través de dm-2 -> dm-0 -> sda3", m)
	}
}

// Sin tabla de montajes se devuelve ERROR, no un mapa vacío: "no he podido
// mirar" no puede acabar significando "no hay nada montado", que es lo que
// dejaba apagar el disco del sistema.
func TestMountedDiskSetSinMountinfo(t *testing.T) {
	raiz := sysfsFalso(t)
	pon(t, "", cabeceraSwaps)
	if err := os.Remove(filepath.Join(raiz, "mountinfo")); err != nil {
		t.Fatal(err)
	}
	m, err := mountedDiskSet()
	if err == nil {
		t.Errorf("err=nil con mountinfo ilegible (mapa=%v)", m)
	}
	if m != nil {
		t.Errorf("mapa=%v, esperaba nil para que nadie lo lea como una respuesta", m)
	}
}

// Y lo mismo si sysfs no se puede listar.
func TestMountedDiskSetSinSysfs(t *testing.T) {
	sysfsFalso(t)
	pon(t, "31 25 8:1 / /mnt/uno rw - ext4 /dev/sda1 rw\n", cabeceraSwaps)
	sysClassBlock = filepath.Join(sysClassBlock, "no-existe")
	if _, err := mountedDiskSet(); err == nil {
		t.Error("err=nil sin poder listar /sys/class/block")
	}
}

// Un major:minor que no corresponde a ningún dispositivo conocido no inventa
// un disco ni rompe la pasada.
func TestMountedDiskSetDispositivoDesconocido(t *testing.T) {
	sysfsFalso(t)
	pon(t, "31 25 253:7 / /mnt/x rw - ext4 /dev/dm-7 rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 0 {
		t.Errorf("%v, esperaba vacío", m)
	}
}

// Los campos opcionales de mountinfo son de número variable, así que el
// major:minor solo se puede leer por su índice fijo (el tercero).
func TestMountinfoMajMin(t *testing.T) {
	const mi = "25 1 252:0 / / rw,relatime shared:1 - ext4 /dev/mapper/pve-root rw\n" +
		"26 25 8:2 /sub /mnt/con\\040espacio rw master:3 propagate_from:2 unbindable - vfat /dev/sda2 rw\n" +
		"corta\n\n"
	got := mountinfoMajMin(mi)
	if len(got) != 2 || got[0] != "252:0" || got[1] != "8:2" {
		t.Errorf("%v, esperaba [252:0 8:2]", got)
	}
}

// #391: btrfs pone un dispositivo anónimo (0:NN) en el major:minor. El disco
// solo sale en la fuente del montaje. Caso: Proxmox instalado sobre btrfs, con
// el ESP sin montar, así que sda no tiene ninguna otra marca.
func TestMountedDiskSetBtrfsPorLaFuente(t *testing.T) {
	sysfsFalso(t)
	pon(t, "26 1 0:37 /@ / rw,relatime shared:1 - btrfs /dev/sda3 rw,subvol=/@\n"+
		"27 26 0:37 /@home /home rw,relatime shared:2 - btrfs /dev/sda3 rw\n"+
		"44 40 0:28 / /dev/shm rw,nosuid shared:3 - tmpfs tmpfs rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sda"] {
		t.Errorf("%v: sda tiene la raíz en btrfs y sale libre", m)
	}
	if m["sdb"] || m["sdc"] {
		t.Errorf("discos libres marcados en uso: %v", m)
	}
}

// RAID1 de btrfs sobre sdb y sdc: mountinfo solo nombra uno de los dos. El
// otro está en /sys/fs/btrfs/<uuid>/devices.
func TestMountedDiskSetBtrfsMultidispositivo(t *testing.T) {
	raiz := sysfsFalso(t)
	devs := filepath.Join(raiz, "fs", "btrfs", "0b7c1a2e-uuid", "devices")
	if err := os.MkdirAll(devs, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"sdb", "sdc"} {
		if err := os.Symlink(filepath.Join(raiz, "devices", "block", d), filepath.Join(devs, d)); err != nil {
			t.Fatal(err)
		}
	}
	pon(t, "30 1 0:40 / /datos rw,relatime shared:9 - btrfs /dev/sdb rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sdb"] || !m["sdc"] {
		t.Errorf("%v: esperaba sdb y sdc (los dos miembros del RAID1)", m)
	}
	if m["sda"] {
		t.Errorf("sda marcado sin estar montado: %v", m)
	}
}

// La fuente por nombre de device-mapper también llega al disco.
func TestMountedDiskSetFuenteMapper(t *testing.T) {
	sysfsFalso(t)
	pon(t, "26 1 0:37 / / rw shared:1 - btrfs /dev/mapper/cryptdata rw\n", cabeceraSwaps)
	m, err := mountedDiskSet()
	if err != nil {
		t.Fatal(err)
	}
	if !m["sda"] || len(m) != 1 {
		t.Errorf("%v, esperaba solo sda (LUKS sobre LV sobre sda3)", m)
	}
}
