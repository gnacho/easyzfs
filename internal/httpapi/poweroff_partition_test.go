package httpapi

import (
	"strings"
	"testing"

	"easyzfs/internal/model"
)

type discosArranque struct{}

func (discosArranque) Disks() []model.Disk {
	return []model.Disk{{Dev: "sda"}, {Dev: "sdb", ByID: "ata-WDC_WD40EFRX-68N_WD-WCC7K1AAAA01", Pool: "tank"}}
}

// #376: la guarda de "disco en uso" solo conoce discos enteros. Con el nombre
// de una partición (incluida la que lleva /) o de un dm se la saltaba y
// llegaba a udisksctl/hdparm, que apagan el disco entero.
func TestApagarPorParticionONombreDmNoSeSaltaLaGuarda(t *testing.T) {
	sysfsFalso(t)
	pon(t, "31 25 8:2 / / rw,relatime shared:5 - ext4 /dev/sda2 rw\n", cabeceraSwaps)
	s := setupPowerOffServer(t)
	s.disks = discosArranque{}

	if rec := postPowerOff(t, s, "sda", `{}`); rec.Code != 409 {
		t.Fatalf("sda (arranque): %d %s, esperaba 409 dev_mounted", rec.Code, rec.Body.String())
	}
	for _, dev := range []string{"sda1", "sda2", "dm-0", "ata-WDC_WD40EFRX-68N_WD-WCC7K1AAAA01"} {
		rec := postPowerOff(t, s, dev, `{"confirm":"`+dev+`"}`)
		if rec.Code != 404 {
			t.Errorf("%s: %d %s, esperaba 404 (no es un disco entero)", dev, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "exec_error") {
			t.Errorf("%s llegó a ejecutar el apagado", dev)
		}
	}
}
