// perf.go — colector de rendimiento (tick 60 s): ARC (tamaño + hit %) y
// throughput por pool ('zpool iostat -Hpy 1 1', una muestra de 1 s que ya
// viene como tasa media — el flag -y descarta la muestra desde el arranque).
//
// ARC: PREFIERE /proc/spl/kstat/zfs/arcstats (estable entre versiones, sin
// ejecutar nada). Si no existe, cae a zarcsummary (≥2.4) o arc_summary
// parseando el texto. Si no hay ninguna fuente, Arc queda nil y la UI oculta
// la tarjeta de rendimiento.
package collectors

import (
	"context"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"easyzfs/internal/executil"
	"easyzfs/internal/model"
)

const perfInterval = 60 * time.Second

// PerfCollector — caché de ARC + iostat por pool.
type PerfCollector struct {
	mu   sync.RWMutex
	perf model.Performance

	// arc — convierte los contadores acumulados del ARC en la tasa del
	// intervalo. Lleva estado (la lectura anterior) y por eso vive aquí, que
	// es lo único que muestrea periódicamente: el handler HTTP no puede
	// calcular un delta porque no sabe cuándo fue la petición anterior (#336).
	arc muestreadorARC
}

// NewPerfCollector crea el colector de rendimiento.
func NewPerfCollector() *PerfCollector {
	return &PerfCollector{perf: model.Performance{Pools: []model.PoolPerf{}}}
}

// muestreadorARC — hit ratio del ARC como DELTA entre dos lecturas.
//
// MEDIDO en citadel-01 (5 semanas de uptime): el acumulado marcaba 97,77% y el
// intervalo de 30 s, 97,24%. La diferencia entre los dos números NO es el
// problema; el problema es que con 12.100 millones de aciertos ya
// contabilizados, mover el porcentaje UN punto exige 128,3 millones de fallos
// más: 28,8 días al ritmo de allí, y 19,1 horas aunque el ARC empezara a fallar
// en el 100% de los accesos. Un indicador que no puede reaccionar a lo que mide
// está contando el mes que tuviste, no el sistema que tienes. Por eso arcstat y
// el resto de herramientas de ZFS lo dan como delta.
//
// No lleva mutex: solo lo toca collect(), que es secuencial dentro del bucle de
// Run. El valor ya publicado se protege con c.mu como el resto de perf.
type muestreadorARC struct {
	hits, misses uint64
	hay          bool
	ultimo       float64
	valido       bool
}

// aplicar sustituye el acumulado de st por la tasa del intervalo, cuando se
// puede. Si no, lo deja como está y lo marca con HitSinceBoot.
func (m *muestreadorARC) aplicar(st *model.ArcStats) {
	if !m.hay {
		m.hits, m.misses, m.hay = st.Hits, st.Misses, true
		return
	}
	// Los contadores solo retroceden si se recargó el módulo: restar la
	// muestra vieja desbordaría uint64 y daría un número inventado, así que se
	// vuelve a empezar desde esta lectura.
	if st.Hits < m.hits || st.Misses < m.misses {
		m.hits, m.misses = st.Hits, st.Misses
		m.valido = false
		return
	}
	dh := st.Hits - m.hits
	dm := st.Misses - m.misses
	m.hits, m.misses = st.Hits, st.Misses
	if dh+dm > 0 {
		m.ultimo = float64(dh) * 100 / float64(dh+dm)
		m.valido = true
	}
	// Con dh+dm == 0 nadie ha tocado el ARC en todo el intervalo: no hay tasa
	// que calcular y se mantiene la última conocida. Poner 0% se leería como
	// "el ARC no acierta nada", que es lo contrario de lo que pasa.
	if m.valido {
		st.HitPct, st.HitSinceBoot = m.ultimo, false
	}
}

// Name implementa Collector.
func (c *PerfCollector) Name() string { return "perf" }

// Run — bucle con ticker (patrón del skill).
func (c *PerfCollector) Run(ctx context.Context) {
	c.collect(ctx)
	t := time.NewTicker(perfInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.collect(ctx)
		}
	}
}

// Performance implementa PerfProvider (copia defensiva).
func (c *PerfCollector) Performance() model.Performance {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := model.Performance{Pools: make([]model.PoolPerf, len(c.perf.Pools))}
	copy(out.Pools, c.perf.Pools)
	if c.perf.Arc != nil {
		arc := *c.perf.Arc
		out.Arc = &arc
	}
	return out
}

// collect — una pasada: ARC + iostat. Los fallos degradan (no matan el tick).
func (c *PerfCollector) collect(ctx context.Context) {
	arc := c.readARC(ctx)
	pools := c.iostat(ctx)
	c.mu.Lock()
	if pools == nil {
		// iostat falló: se conserva el último rendimiento por pool en vez de
		// vaciarlo hasta la pasada siguiente (#466).
		pools = c.perf.Pools
	}
	c.perf = model.Performance{Arc: arc, Pools: pools}
	c.mu.Unlock()
}

// iostat — 'zpool iostat -Hpy 1 1': una muestra de 1 segundo (ya es tasa,
// con -y se descarta la muestra acumulada desde el arranque).
func (c *PerfCollector) iostat(ctx context.Context) []model.PoolPerf {
	out, err := executil.Run(ctx, 15*time.Second, "zpool", "iostat", "-Hpy", "1", "1")
	if err != nil {
		log.Printf("perf iostat: %v", err)
		return nil // conservar la caché anterior
	}
	return parseIostat(string(out))
}

// parseIostat — salida tabular -Hp: 'name alloc free r_ops w_ops r_bw w_bw'.
// Sin -v solo hay líneas de pool (una por pool). -p da bytes crudos.
func parseIostat(out string) []model.PoolPerf {
	pools := []model.PoolPerf{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 7 {
			continue
		}
		r, err1 := strconv.ParseFloat(f[5], 64)
		w, err2 := strconv.ParseFloat(f[6], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		pools = append(pools, model.PoolPerf{Name: f[0], ReadBps: r, WriteBps: w})
	}
	return pools
}

// --- ARC ---

// arcstatsPath — variable, no constante, para poder apuntarla a un árbol de
// prueba (mismo motivo que sysClassHwmon en sensors.go).
var arcstatsPath = "/proc/spl/kstat/zfs/arcstats"

// readARC — tamaño y hit % del ARC: /proc primero, texto de (z)arc_summary
// como respaldo. nil = sin fuente disponible en este sistema.
func (c *PerfCollector) readARC(ctx context.Context) *model.ArcStats {
	if b, err := os.ReadFile(arcstatsPath); err == nil {
		if st, ok := parseArcstats(string(b)); ok {
			c.arc.aplicar(st)
			return st
		}
	}
	// Fallback CLI: zarcsummary (≥2.4) o arc_summary (versiones viejas).
	for _, name := range []string{"zarcsummary", "arc_summary"} {
		// Sin sudo: son informes de solo lectura y ningún sudoers los
		// autoriza, así que elevarlos solo servía para perder el respaldo.
		if out, err := executil.RunDirect(ctx, 10*time.Second, name); err == nil {
			if st, ok := parseArcSummary(string(out)); ok {
				return st
			}
		}
	}
	return nil
}

// parseArcstats — /proc/spl/kstat/zfs/arcstats: líneas 'name type data'.
// Campos: size (bytes actuales del ARC), hits, misses (acumulados).
func parseArcstats(content string) (*model.ArcStats, bool) {
	var size, hits, misses uint64
	var seenSize, seenHits, seenMisses bool
	for _, line := range strings.Split(content, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		v, err := strconv.ParseUint(f[2], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "size":
			size, seenSize = v, true
		case "hits":
			hits, seenHits = v, true
		case "misses":
			misses, seenMisses = v, true
		}
	}
	if !seenSize || !seenHits || !seenMisses {
		return nil, false
	}
	// El ratio NO se calcula aquí: hits y misses son acumulados desde que se
	// cargó el módulo, y el cociente de dos contadores de meses no se puede
	// mover (#336). Lo convierte en tasa muestreadorARC, que es quien recuerda
	// la lectura anterior. El acumulado viaja aparte para el primer intervalo.
	st := &model.ArcStats{SizeBytes: size, Hits: hits, Misses: misses}
	if total := hits + misses; total > 0 {
		st.HitPct = float64(hits) * 100 / float64(total)
		st.HitSinceBoot = true
	}
	return st, true
}

// arcSizeRe / arcHitRe — campos del texto de arc_summary/zarcsummary:
// 'ARC size (current):                    25.4 %   3.99 GiB' y
// 'ARC hit ratio:    92.6%   ...' (los formatos varían; mejor esfuerzo).
var (
	arcSizeRe = regexp.MustCompile(`(?i)ARC size \(current\):\s+[\d.]+\s*%\s+([\d.]+)\s+([KMGTPE]?i?B)`)
	arcHitRe  = regexp.MustCompile(`(?i)ARC (?:total )?hit ratio:\s+([\d.]+)\s*%`)
)

// parseArcSummary — texto de arc_summary/zarcsummary (respaldo sin /proc).
func parseArcSummary(out string) (*model.ArcStats, bool) {
	sm := arcSizeRe.FindStringSubmatch(out)
	hm := arcHitRe.FindStringSubmatch(out)
	if sm == nil && hm == nil {
		return nil, false
	}
	st := &model.ArcStats{}
	if sm != nil {
		unit := strings.TrimSuffix(strings.ToUpper(sm[2]), "IB") // "GiB" → "G" (parseHumanSize espera sufijo simple)
		if sz, ok := parseHumanSize(sm[1] + unit); ok {
			st.SizeBytes = sz
		}
	}
	if hm != nil {
		st.HitPct, _ = strconv.ParseFloat(hm[1], 64)
		// arc_summary/zarcsummary dan el porcentaje ya calculado sobre los
		// contadores acumulados y no publican los contadores: aquí no se puede
		// restar nada, así que este camino es acumulado SIEMPRE y se dice
		// (#336). Por eso readARC tampoco lo pasa por el muestreador.
		st.HitSinceBoot = true
	}
	return st, true
}
