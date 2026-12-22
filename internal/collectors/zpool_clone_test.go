// zpool_clone_test.go — #239: el provider real tiene que entregar pools que el
// consumidor pueda mutar sin tocar la caché.
package collectors

import (
	"testing"

	"easyzfs/internal/model"
)

func TestZpoolCollectorPoolsAreIsolated(t *testing.T) {
	c := &ZpoolCollector{}
	c.pools = []model.Pool{{
		Name:  "tank",
		Vdevs: []model.Vdev{{Dev: "sda", Path: "/dev/sda"}},
	}}

	a := c.Pools()
	a[0].Vdevs[0].TempC = 99

	if c.pools[0].Vdevs[0].TempC != 0 {
		t.Errorf("la caché del colector quedó en TempC=%v: Pools() comparte el array de vdevs",
			c.pools[0].Vdevs[0].TempC)
	}
	if b := c.Pools(); b[0].Vdevs[0].TempC != 0 {
		t.Errorf("una segunda llamada ve TempC=%v escrito por la primera", b[0].Vdevs[0].TempC)
	}
}

func TestMockPoolsAreIsolated(t *testing.T) {
	m := &Mock{}
	m.pools = []model.Pool{{
		Name:  "tank",
		Vdevs: []model.Vdev{{Dev: "sda", Path: "/dev/sda"}},
	}}

	a := m.Pools()
	a[0].Vdevs[0].TempC = 99

	if m.pools[0].Vdevs[0].TempC != 0 {
		t.Errorf("la caché del mock quedó en TempC=%v", m.pools[0].Vdevs[0].TempC)
	}
}
