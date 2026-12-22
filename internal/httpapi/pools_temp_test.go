// pools_temp_test.go — #239. GET /api/pools corría una carrera contra sí mismo:
// Pools() entregaba una copia superficial y el handler escribía la temperatura
// a través del array de vdevs compartido con la caché del colector.
package httpapi

import (
	"net/http/httptest"
	"sync"
	"testing"

	"easyzfs/internal/config"
	"easyzfs/internal/model"
)

// cachePools imita a un PoolProvider real: candado, y la caché viva detrás.
type cachePools struct {
	mu    sync.RWMutex
	pools []model.Pool
}

func (c *cachePools) Pools() []model.Pool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return model.ClonePools(c.pools)
}
func (c *cachePools) Datasets() []model.Dataset           { return nil }
func (c *cachePools) SnapshotGroups() []model.SnapGroup   { return nil }
func (c *cachePools) History(string) []model.HistoryEntry { return nil }

func (c *cachePools) cachedTemp() float64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.pools[0].Vdevs[0].TempC
}

// switchDisks — DiskProvider con la temperatura conmutable, para simular un
// disco que deja de reportarla (retirado, o SMART que empieza a fallar).
type switchDisks struct {
	mu   sync.RWMutex
	temp *float64
}

func (d *switchDisks) Disks() []model.Disk {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return []model.Disk{{Dev: "sdb", ByID: "ata-X", Pool: "tank", TempC: d.temp}}
}
func (d *switchDisks) set(v *float64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.temp = v
}

func tempServer() (*Server, *cachePools, *switchDisks) {
	cp := &cachePools{pools: []model.Pool{{
		Name:  "tank",
		Vdevs: []model.Vdev{{Dev: "sdb", Path: "/dev/sdb", Role: "raidz2", Status: "ONLINE"}},
	}}}
	sd := &switchDisks{}
	return &Server{cfg: &config.Config{Mock: true}, pools: cp, disks: sd}, cp, sd
}

func getPools(s *Server) {
	s.listPools(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/pools", nil))
}

// El handler no puede dejar nada escrito en la caché del provider. Cuando lo
// hacía, un disco que dejaba de reportar temperatura seguía mostrando la
// última conocida indefinidamente.
func TestListPoolsDoesNotPolluteCache(t *testing.T) {
	s, cp, sd := tempServer()
	temp := 41.5
	sd.set(&temp)

	getPools(s)
	if got := cp.cachedTemp(); got != 0 {
		t.Errorf("la caché del provider quedó con TempC=%v tras una petición", got)
	}

	// El disco deja de reportar: la siguiente respuesta no puede arrastrar 41.5.
	sd.set(nil)
	getPools(s)
	if got := cp.cachedTemp(); got != 0 {
		t.Errorf("temperatura fantasma en la caché: TempC=%v con el disco sin datos", got)
	}
}

// Dos pestañas del navegador, o la UI y un cliente MCP a la vez.
func TestListPoolsConcurrentRequests(t *testing.T) {
	s, _, sd := tempServer()
	temp := 41.5
	sd.set(&temp)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < 100; n++ {
				getPools(s)
			}
		}()
	}
	wg.Wait()
}
