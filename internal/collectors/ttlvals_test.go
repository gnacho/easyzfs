// ttlvals_test.go — los valores leídos con TTL se conservan entre pasadas.
package collectors

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzfs/internal/model"
)

// fakePoolProps — zpool/zfs falsos con autotrim=on, ratio 1.50x y un TRIM
// en curso; anotan cada llamada en logFile.
//
// El TRIM va en la columna del vdev, que es donde lo pone zpool de verdad
// (print_status_trim). Antes este fake imprimía 'scan: trim in progress',
// una línea que no existe en ninguna versión, y por eso el test pasaba
// contra un parser que tampoco funcionaba (#278).
func fakePoolProps(t *testing.T) (logFile string) {
	t.Helper()
	dir := t.TempDir()
	logFile = filepath.Join(dir, "calls.log")
	zpool := `#!/bin/sh
echo "$@" >> ` + logFile + `
case "$1" in
get) printf 'autotrim\ton\n' ;;
status) printf '  pool: tank\n state: ONLINE\nconfig:\n\n\tNAME\tSTATE\tREAD WRITE CKSUM\n\ttank\tONLINE\t0 0 0\n\t  sda\tONLINE\t0 0 0  (45%% trimmed, started at Thu Dec 17 10:00:00 2026)\n' ;;
esac
exit 0
`
	zfs := `#!/bin/sh
echo "$@" >> ` + logFile + `
echo 1.50x
`
	sudo := `#!/bin/sh
while [ $# -gt 0 ]; do case "$1" in -*) shift;; *) break;; esac; done
exec "$@"
`
	for name, body := range map[string]string{"zpool": zpool, "zfs": zfs, "sudo": sudo} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logFile
}

// fill — lo que hace fullCollect con cada Pool recién listado.
func fill(c *ZpoolCollector, p *model.Pool, now time.Time) {
	ctx := context.Background()
	c.fillTrim(ctx, p, now)
	c.fillCompressRatio(ctx, p, now)
	c.fillPoolProps(ctx, p, now)
}

func checkProps(t *testing.T, when string, p *model.Pool) {
	t.Helper()
	if !p.Autotrim || p.CompRatio != 1.5 || p.Scrub.Kind != "trim" || p.Scrub.State != "running" {
		t.Fatalf("%s: autotrim=%v ratio=%v scan=%s/%s; esperaba on, 1.5 y trim en curso",
			when, p.Autotrim, p.CompRatio, p.Scrub.Kind, p.Scrub.State)
	}
}

func TestTTLValuesKeptBetweenPasses(t *testing.T) {
	logFile := fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	now := time.Now()

	first := &model.Pool{Name: "tank"}
	fill(c, first, now)
	checkProps(t, "primera lectura", first)
	calls := len(readCalls(t, logFile))

	// Pasada siguiente, dentro del TTL: Pool nuevo (como hace listPools),
	// mismos valores y ningún comando más.
	second := &model.Pool{Name: "tank"}
	fill(c, second, now.Add(time.Second))
	checkProps(t, "dentro del TTL", second)
	if got := len(readCalls(t, logFile)); got != calls {
		t.Fatalf("dentro del TTL no debería ejecutar comandos (%d → %d)", calls, got)
	}
}

func TestTTLTrimDoesNotHideRunningScrub(t *testing.T) {
	fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	now := time.Now()
	fill(c, &model.Pool{Name: "tank"}, now)

	p := &model.Pool{Name: "tank", Scrub: model.ScrubInfo{State: "running", Kind: "scrub"}}
	fill(c, p, now.Add(time.Second))
	if p.Scrub.Kind != "scrub" {
		t.Fatalf("un scrub en curso manda sobre el TRIM guardado, got %s", p.Scrub.Kind)
	}
}

func TestForgetPoolPropsRereadsNextPass(t *testing.T) {
	logFile := fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	now := time.Now()
	fill(c, &model.Pool{Name: "tank"}, now)
	calls := len(readCalls(t, logFile))

	c.ForgetPoolProps("tank")
	c.expireTTLVals([]model.Pool{{Name: "tank"}})
	fill(c, &model.Pool{Name: "tank"}, now.Add(time.Second))
	if got := len(readCalls(t, logFile)); got != calls+3 {
		t.Fatalf("tras ForgetPoolProps esperaba 3 lecturas nuevas (%d → %d)", calls, got)
	}
}

func TestVanishedPoolForgetsTTLValues(t *testing.T) {
	logFile := fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	now := time.Now()
	fill(c, &model.Pool{Name: "tank"}, now)

	// El pool desaparece de la lista: sus valores se olvidan y un pool nuevo
	// con el mismo nombre se lee desde cero.
	c.expireTTLVals(nil)
	if len(c.ttlVals) != 0 {
		t.Fatalf("quedan valores de un pool que ya no existe: %v", c.ttlVals)
	}
	calls := len(readCalls(t, logFile))
	fill(c, &model.Pool{Name: "tank"}, now.Add(time.Second))
	if got := len(readCalls(t, logFile)); got != calls+3 {
		t.Fatalf("un pool nuevo con el mismo nombre debería leerse de nuevo (%d → %d)", calls, got)
	}
}

// Las pasadas ligeras (UI cerrada) no leen las propiedades con TTL, pero
// tampoco deben dejarlas a cero: reutilizan lo último leído.
func TestLightPassKeepsTTLValues(t *testing.T) {
	fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	fill(c, &model.Pool{Name: "tank"}, time.Now())

	p := &model.Pool{Name: "tank"}
	c.applyTTLVals(p)
	checkProps(t, "pasada ligera", p)
}

// issue #197: lightCollect también debe olvidar los valores de un pool que
// ha cambiado de identidad (mismo nombre, GUID distinto), igual que
// fullCollect, para que un pool nuevo con el mismo nombre no herede el
// autotrim/compressratio/TRIM del anterior mientras la UI está cerrada
// (antes de este fix solo fullCollect llamaba a expireTTLVals; lightCollect
// llamaba a applyTTLVals directamente, y expireTTLVals solo miraba ausencia
// por nombre, que no detecta una recreación atómica con el mismo nombre).
func TestLightCollectForgetsVanishedPool(t *testing.T) {
	fakePoolProps(t)
	c := NewZpoolCollector(nil, nil, nil, 0, 0, 0, func() int { return 0 })
	fill(c, &model.Pool{Name: "tank"}, time.Now())
	c.lastGUID = map[string]string{"tank": "old-guid"}

	// El pool "tank" se destruye y se recrea fuera de la app (CLI directo),
	// con un GUID distinto: listPools lo sigue viendo presente con el mismo
	// nombre, nunca ausente. Reproduce exactamente lo que hace lightCollect:
	// expireTTLVals(pools) seguido de applyTTLVals.
	pools := []model.Pool{{Name: "tank", GUID: "new-guid"}}
	c.expireTTLVals(pools)
	c.applyTTLVals(&pools[0])

	if pools[0].Autotrim || pools[0].CompRatio != 0 || pools[0].Scrub.Kind == "trim" {
		t.Fatalf("el pool 'tank' recreado heredó valores del anterior: autotrim=%v compRatio=%v scan=%s/%s",
			pools[0].Autotrim, pools[0].CompRatio, pools[0].Scrub.Kind, pools[0].Scrub.State)
	}
}

// El checkpoint se toma de 'zpool status': la propiedad 'checkpoint' es su
// tamaño y vale "-" mientras se descarta.
func TestCheckpointFromStatus(t *testing.T) {
	c := &ZpoolCollector{}
	cases := map[string]bool{
		`{"pools":{"tank":{"name":"tank","state":"ONLINE","vdevs":{},"checkpoint_stats":{"state":"EXISTS","space":"40.5K"}}}}`: true,
		`{"pools":{"tank":{"name":"tank","state":"ONLINE","vdevs":{},"checkpoint_stats":{"state":"DISCARDING"}}}}`:             false,
		`{"pools":{"tank":{"name":"tank","state":"ONLINE","vdevs":{}}}}`:                                                       false,
	}
	for js, want := range cases {
		p := &model.Pool{Name: "tank"}
		if !c.parseStatusJSON([]byte(js), p) {
			t.Fatalf("parseStatusJSON rechazó %s", js)
		}
		if p.Checkpoint != want {
			t.Errorf("JSON %s: checkpoint=%v, esperaba %v", js, p.Checkpoint, want)
		}
	}
	texts := map[string]bool{
		"  pool: tank\n state: ONLINE\ncheckpoint: created Thu Dec 17 14:14:22 2026, consumes 40.5K\nconfig:\n": true,
		"  pool: tank\n state: ONLINE\ncheckpoint: discarding\nconfig:\n":                                       false,
		"  pool: tank\n state: ONLINE\nconfig:\n":                                                               false,
	}
	for txt, want := range texts {
		p := &model.Pool{Name: "tank"}
		c.parseStatusText(txt, p)
		if p.Checkpoint != want {
			t.Errorf("texto %q: checkpoint=%v, esperaba %v", txt, p.Checkpoint, want)
		}
	}
}
