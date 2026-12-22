// pools_test.go — #239. ClonePools existe porque `copy()` sobre un []Pool es
// superficial: copia el slice header de Vdevs, no el array.
package model

import "testing"

func srcPools() []Pool {
	return []Pool{{
		Name:       "tank",
		RaidzVdevs: []string{"raidz2-0"},
		Vdevs: []Vdev{
			{Dev: "sda", Path: "/dev/sda"},
			{Dev: "sdb", Path: "/dev/sdb"},
		},
	}}
}

// Escribir en el clon no puede tocar el original. Esto es exactamente lo que
// fallaba: el stitching de temperaturas escribía en la caché del colector.
func TestClonePoolsIsolatesNestedSlices(t *testing.T) {
	src := srcPools()
	clone := ClonePools(src)

	clone[0].Name = "mutado"
	clone[0].Vdevs[0].TempC = 99
	clone[0].Vdevs[1].Dev = "otro"
	clone[0].RaidzVdevs[0] = "cambiado"

	if src[0].Name != "tank" {
		t.Errorf("Name del origen = %q", src[0].Name)
	}
	if src[0].Vdevs[0].TempC != 0 {
		t.Errorf("Vdevs[0].TempC del origen = %v: el clon comparte el array de vdevs", src[0].Vdevs[0].TempC)
	}
	if src[0].Vdevs[1].Dev != "sdb" {
		t.Errorf("Vdevs[1].Dev del origen = %q: el clon comparte el array de vdevs", src[0].Vdevs[1].Dev)
	}
	if src[0].RaidzVdevs[0] != "raidz2-0" {
		t.Errorf("RaidzVdevs[0] del origen = %q: el clon comparte el array", src[0].RaidzVdevs[0])
	}
}

// Y al revés: tocar el original después no debe verse en un clon ya entregado.
func TestClonePoolsCloneSurvivesSourceMutation(t *testing.T) {
	src := srcPools()
	clone := ClonePools(src)
	src[0].Vdevs[0].TempC = 55
	if clone[0].Vdevs[0].TempC != 0 {
		t.Errorf("el clon ve la mutación posterior del origen: %v", clone[0].Vdevs[0].TempC)
	}
}

// Un nil sigue siendo nil: el JSON de la API distingue null de [].
func TestClonePoolsKeepsNil(t *testing.T) {
	clone := ClonePools([]Pool{{Name: "tank"}})
	if clone[0].Vdevs != nil {
		t.Errorf("Vdevs nil se convirtió en %#v", clone[0].Vdevs)
	}
	if clone[0].RaidzVdevs != nil {
		t.Errorf("RaidzVdevs nil se convirtió en %#v", clone[0].RaidzVdevs)
	}
	if got := ClonePools(nil); len(got) != 0 {
		t.Errorf("ClonePools(nil) = %#v", got)
	}
}

func TestAttachVdevTemps(t *testing.T) {
	t38, t41 := 38.0, 41.5
	pools := []Pool{{Name: "tank", Vdevs: []Vdev{
		{Dev: "sda", Path: "/dev/sda1"},          // por Path, con partición
		{Dev: "ata-WDC_X", Path: ""},             // por ByID, sin Path
		{Dev: "sdz", Path: "/dev/sdz"},           // sin disco: se queda a 0
		{Dev: "nvme0n1", Path: "/dev/nvme0n1p3"}, // partición estilo pN
	}}}
	disks := []Disk{
		{Dev: "sda", TempC: &t38},
		{Dev: "sdc", ByID: "ata-WDC_X", TempC: &t41},
		{Dev: "sdz"}, // presente pero sin temperatura
		{Dev: "nvme0n1", TempC: &t38},
	}
	AttachVdevTemps(pools, disks)

	want := []float64{38, 41.5, 0, 38}
	for i, w := range want {
		if pools[0].Vdevs[i].TempC != w {
			t.Errorf("Vdevs[%d] (%s/%s) TempC = %v, esperado %v",
				i, pools[0].Vdevs[i].Dev, pools[0].Vdevs[i].Path, pools[0].Vdevs[i].TempC, w)
		}
	}
}

// Sin disco con temperatura no se toca nada (y no se revienta con nil).
func TestAttachVdevTempsNoData(t *testing.T) {
	pools := []Pool{{Name: "tank", Vdevs: []Vdev{{Dev: "sda", TempC: 12}}}}
	AttachVdevTemps(pools, nil)
	AttachVdevTemps(pools, []Disk{{Dev: "sda"}}) // TempC nil
	AttachVdevTemps(nil, []Disk{{Dev: "sda"}})
	if pools[0].Vdevs[0].TempC != 12 {
		t.Errorf("TempC = %v: sin datos no se debe tocar", pools[0].Vdevs[0].TempC)
	}
}

func TestVdevKey(t *testing.T) {
	for in, want := range map[string]string{
		"/dev/sdb1":                 "sdb",
		"/dev/sdb":                  "sdb",
		"sdb1":                      "sdb",
		"/dev/nvme0n1p2":            "nvme0n1",
		"/dev/disk/by-id/ata-WDC_X": "ata-WDC_X",
		// El sufijo -partN de un nombre by-id NO se quita, y da igual: el
		// único productor de estas cadenas es resolveVdevPaths, que llama a
		// resolveDevPath, que hace EvalSymlinks y devuelve el target del
		// kernel ("/dev/sda1"), nunca el symlink by-id. Comprobado contra un
		// pool real con vdevs mixtos: `wwn-…-part1` llega aquí como
		// "/dev/sda1" y sí casa con el disco. El caso by-id solo se da si
		// alguien llama a VdevKey con el Dev crudo.
		"disk/by-id/ata-WDC_X-part1": "ata-WDC_X-part1",
		"":                           "",
	} {
		if got := VdevKey(in); got != want {
			t.Errorf("VdevKey(%q) = %q, esperado %q", in, got, want)
		}
	}
}
