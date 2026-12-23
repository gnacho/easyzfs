// sensors_hwmon_test.go — resolución hwmon → dispositivo de bloque (#267).
// Las formas reproducidas son las MEDIDAS en sysfs, no inventadas: el hwmon de
// NVMe cuelga del controlador ('…/nvme/nvme0', verificado en systemd 262 y en
// el host de producción, donde los dos NVMe enlazaban a 'nvme0' y 'nvme1') y el
// de drivetemp cuelga del dispositivo SCSI ('…/target2:0:0/2:0:0:0', con el
// bloque en 'device/block/sda').
package collectors

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

// mkHwmon — crea …/<hwmon>/device apuntando (relativo, como sysfs) al
// directorio del dispositivo padre, con los hijos indicados.
func mkHwmon(t *testing.T, root, hwmon, devPath string, children []string) string {
	t.Helper()
	dir := filepath.Join(root, hwmon)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dev := filepath.Join(root, devPath)
	for _, c := range children {
		if err := os.MkdirAll(filepath.Join(dev, c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	rel, err := filepath.Rel(dir, dev)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, filepath.Join(dir, "device")); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHwmonDevicesNVMeController(t *testing.T) {
	root := t.TempDir()
	// El controlador trae el namespace, el char genérico y, con multipath, la
	// ruta oculta. Solo el namespace es un disco.
	dir := mkHwmon(t, root, "hwmon1", "devices/pci0000:00/nvme/nvme0",
		[]string{"nvme0n1", "ng0n1", "nvme0c0n1", "power"})
	got := hwmonDevices(dir)
	if len(got) != 1 || got[0] != "nvme0n1" {
		t.Errorf("hwmonDevices = %v, esperaba [nvme0n1]", got)
	}
}

// Un controlador con varios namespaces expone UNA temperatura del aparato
// entero: todos ellos deben recibirla.
func TestHwmonDevicesNVMeVariosNamespaces(t *testing.T) {
	root := t.TempDir()
	dir := mkHwmon(t, root, "hwmon0", "devices/nvme/nvme3",
		[]string{"nvme3n1", "nvme3n2", "ng3n1"})
	got := hwmonDevices(dir)
	sort.Strings(got)
	if len(got) != 2 || got[0] != "nvme3n1" || got[1] != "nvme3n2" {
		t.Errorf("hwmonDevices = %v, esperaba [nvme3n1 nvme3n2]", got)
	}
}

// drivetemp: el hwmon cuelga del dispositivo SCSI, cuyo nombre ('2:0:0:0') no
// dice nada; el bloque está en 'device/block/sda'.
func TestHwmonDevicesDrivetempSCSI(t *testing.T) {
	root := t.TempDir()
	dir := mkHwmon(t, root, "hwmon2", "devices/pci0000:00/ata3/host2/target2:0:0/2:0:0:0",
		[]string{"block/sda", "scsi_disk", "power"})
	got := hwmonDevices(dir)
	if len(got) != 1 || got[0] != "sda" {
		t.Errorf("hwmonDevices = %v, esperaba [sda]", got)
	}
}

// Un hwmon que no es de disco (acpitz, k10temp, amdgpu) no debe resolver nada.
func TestHwmonDevicesNoEsDisco(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct{ hwmon, dev string }{
		{"hwmon3", "devices/virtual/thermal/thermal_zone0"},
		{"hwmon4", "devices/pci0000:00/0000:00:18.3"},
	} {
		dir := mkHwmon(t, root, tc.hwmon, tc.dev, []string{"power", "subsystem"})
		if got := hwmonDevices(dir); len(got) != 0 {
			t.Errorf("%s: hwmonDevices = %v, esperaba vacío", tc.hwmon, got)
		}
	}
}

// Sin enlace 'device' (hwmon virtual) no hay nada que resolver y no debe
// reventar.
func TestHwmonDevicesSinEnlace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "hwmon9")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := hwmonDevices(dir); len(got) != 0 {
		t.Errorf("hwmonDevices = %v, esperaba vacío", got)
	}
}

// Último recurso: si algún driver registrara el hwmon contra el bloque mismo,
// el nombre sigue saliendo del texto del enlace.
func TestHwmonDevicesDesdeElEnlace(t *testing.T) {
	root := t.TempDir()
	dir := mkHwmon(t, root, "hwmon5", "devices/pci0000:00/ata1/host0/target0:0:0/0:0:0:0/block/sdb", nil)
	if got := hwmonDevices(dir); len(got) != 1 || got[0] != "sdb" {
		t.Errorf("hwmonDevices = %v, esperaba [sdb]", got)
	}
}
