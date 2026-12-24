// zpool.go — colector ZFS: pools (list + status con JSON/fallback), datasets,
// snapshots. Intervalo 30 s. Publica pool.status / scrub.progress solo en cambios.
package collectors

import (
	"context"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"easyzfs/internal/alerts"
	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

const (
	zpoolIntervalDef = 10 * time.Second // full collect con la UI abierta (#126)
	zpoolAlertDef    = 60 * time.Second // heartbeat de salud con la UI cerrada
	zpoolIdleDef     = 5 * time.Minute  // full collect con la UI cerrada
	zpoolMaxBackoff  = 5 * time.Minute
	zpoolFailsStale  = 3                // fallos seguidos antes de declarar la fuente stale
	seriesInterval   = 10 * time.Minute // persistir series con esta cadencia minima
	historyTTL       = 10 * time.Minute // re-leer 'zpool history' como maximo con esta cadencia
	historyTimeout   = 90 * time.Second // historiales grandes (bigtank: ~20 s / 275 MB)
	propTTL          = 5 * time.Minute  // propiedades estables: autotrim, checkpoint, compressratio
	trimTTL          = 2 * time.Minute  // estado TRIM no cambia tan rapido; reduce llamadas -t
)

// ZpoolCollector — caché de pools, datasets y snapshots.
type ZpoolCollector struct {
	db *sql.DB
	h  *hub.Hub
	al *alerts.Alerter

	mu        sync.RWMutex
	pools     []model.Pool
	datasets  []model.Dataset
	snaps     []model.Snapshot
	history   map[string][]model.HistoryEntry
	historyAt map[string]time.Time

	fails      int
	stale      bool
	prevStatus map[string]string
	prevPct    map[string]int
	// prevDoneTs - Ts del último scan terminado ya publicado, por pool. Un scan
	// que empieza y acaba entre dos recolectas deja prevPct en 100, como el
	// anterior; solo su fecha lo delata (#463).
	prevDoneTs map[string]time.Time
	lastSeries map[string]time.Time
	// prevVdevErrs — contadores READ/WRITE/CKSUM de la pasada anterior, por
	// pool y dispositivo. Ver applyVdevErrDeltas.
	prevVdevErrs map[string]vdevErrs

	// Intervalos dinamicos segun presencia de UI (#126).
	// ritmo — decisión del intervalo. Se fija en un test ANTES de arrancar la
	// goroutine para poder mirar su estado sin medir tiempos de pared, que es
	// como el CI cazó el data race de #326.
	ritmo *ritmoZpool

	activeInterval time.Duration // full collect con UI abierta
	alertInterval  time.Duration // heartbeat de salud con UI cerrada
	idleInterval   time.Duration // full collect con UI cerrada
	lastFull       time.Time
	presenceFn     func() int // suscriptores SSE; 0 = nadie con la UI abierta

	// Cache de propiedades estables y de trim para no repetir comandos en
	// cada tick del colector.
	lastPropsAt map[string]time.Time
	// ttlVals — últimos valores leídos con TTL, por pool. Cada pasada crea
	// los Pool desde cero; sin esta copia, autotrim, compressratio y el
	// estado de TRIM quedaban a cero hasta vencer el TTL.
	ttlVals map[string]*poolTTLVals
	// lastGUID — último GUID visto por nombre de pool (issue #197). Si el
	// nombre persiste pero el GUID cambia, es un pool distinto (destruido y
	// recreado con el mismo nombre sin que listPools lo viera nunca
	// ausente): expireTTLVals usa esto para no heredarle los valores con
	// TTL del pool anterior.
	lastGUID map[string]string

	// forget — pools cuyas lecturas con TTL se repiten en la próxima
	// recolecta completa (tras cambiar autotrim). Lo vacía Run.
	forgetMu sync.Mutex
	forget   map[string]bool
	// historyForget - pools cuyo historial se relee en la próxima pasada de
	// runHistory sin esperar al TTL, tras una mutación de la propia app
	// (#410). historyForgetAll: todos (la ruta no decía cuál). Bajo forgetMu.
	historyForget    map[string]bool
	historyForgetAll bool
	// historyGUID - GUID del pool cuando se leyó su historial. Si cambia, es
	// otro pool con el mismo nombre y el historial del anterior no vale
	// (#410, como #197 para los valores con TTL). Solo lo toca runHistory.
	historyGUID map[string]string

	// refreshCh despierta el bucle Run tras una mutacion (autotrim, trim...):
	// sin el la UI veria el valor antiguo hasta el proximo tick.
	// Buffer 1 = debounce: una rafaga de mutaciones produce UNA recolecta.
	refreshCh chan struct{}

	// refreshWaiters — peticiones de Refresh que esperan a que termine la
	// siguiente recolecta bajo demanda; Run las cierra al acabarla.
	refreshMu      sync.Mutex
	refreshWaiters []chan struct{}
	// stopped se cierra al salir Run: Refresh deja de esperar recolectas que
	// ya nadie hará (apagado del servicio).
	stopped chan struct{}
	// historyCh avisa a runHistory tras cada recolecta completa (buffer 1).
	historyCh chan struct{}
}

// NewZpoolCollector crea el colector. Cero en cualquier intervalo usa su default.
// presenceFn devuelve el numero de suscriptores SSE; se inyecta desde Build.
func NewZpoolCollector(d *sql.DB, h *hub.Hub, al *alerts.Alerter,
	activeInterval, alertInterval, idleInterval time.Duration,
	presenceFn func() int) *ZpoolCollector {
	if activeInterval <= 0 {
		activeInterval = zpoolIntervalDef
	}
	if alertInterval <= 0 {
		alertInterval = zpoolAlertDef
	}
	if idleInterval <= 0 {
		idleInterval = zpoolIdleDef
	}
	return &ZpoolCollector{
		db:             d,
		h:              h,
		al:             al,
		activeInterval: activeInterval,
		alertInterval:  alertInterval,
		idleInterval:   idleInterval,
		presenceFn:     presenceFn,
		prevStatus:     map[string]string{},
		prevPct:        map[string]int{},
		prevDoneTs:     map[string]time.Time{},
		prevVdevErrs:   map[string]vdevErrs{},
		lastSeries:     map[string]time.Time{},
		lastPropsAt:    map[string]time.Time{},
		history:        map[string][]model.HistoryEntry{},
		historyAt:      map[string]time.Time{},
		refreshCh:      make(chan struct{}, 1),
		stopped:        make(chan struct{}),
		historyCh:      make(chan struct{}, 1),
	}
}

// poolTTLVals — valores de un pool que se leen con TTL.
type poolTTLVals struct {
	autotrim  bool
	compRatio float64
	trim      *model.ScrubInfo // último estado de TRIM leído (nil: ninguno)
}

// ttl devuelve (creándolos si hace falta) los valores con TTL de un pool.
func (c *ZpoolCollector) ttl(pool string) *poolTTLVals {
	if c.ttlVals == nil {
		c.ttlVals = map[string]*poolTTLVals{}
	}
	v := c.ttlVals[pool]
	if v == nil {
		v = &poolTTLVals{}
		c.ttlVals[pool] = v
	}
	return v
}

// applyTTLVals copia en p los últimos valores leídos con TTL, sin ejecutar
// comandos (pasadas ligeras). Un scrub/resilver en curso manda sobre el TRIM.
func (c *ZpoolCollector) applyTTLVals(p *model.Pool) {
	v := c.ttlVals[p.Name]
	if v == nil {
		return
	}
	p.Autotrim, p.CompRatio = v.autotrim, v.compRatio
	if v.trim != nil && p.Scrub.State != "running" {
		p.Scrub = *v.trim
	}
}

// ForgetPoolProps hace que la próxima recolecta completa vuelva a leer
// autotrim, compressratio y TRIM del pool sin esperar a su TTL
// (tras una mutación que los cambia). Se puede llamar desde cualquier goroutine.
func (c *ZpoolCollector) ForgetPoolProps(pool string) {
	c.forgetMu.Lock()
	defer c.forgetMu.Unlock()
	if c.forget == nil {
		c.forget = map[string]bool{}
	}
	c.forget[pool] = true
}

// ForgetPoolHistory hace que la próxima pasada de runHistory relea el
// historial del pool sin esperar a historyTTL: los comandos que acaba de
// ejecutar la propia app salen al momento en vez de tardar hasta 10 minutos
// (#410). Con pool "" se marcan todos. Se puede llamar desde cualquier
// goroutine; conviene llamarlo ANTES de pedir la recolecta, que es la que
// despierta a runHistory.
func (c *ZpoolCollector) ForgetPoolHistory(pool string) {
	c.forgetMu.Lock()
	defer c.forgetMu.Unlock()
	if pool == "" {
		c.historyForgetAll = true
		return
	}
	if c.historyForget == nil {
		c.historyForget = map[string]bool{}
	}
	c.historyForget[pool] = true
}

// expireTTLVals — en cada recolecta (completa o ligera): aplica los
// ForgetPoolProps pendientes y olvida los pools que ya no existen o que han
// cambiado de identidad (un pool nuevo con el mismo nombre no hereda los
// valores del anterior, issue #197).
//
// La ausencia en la lista (zpool destruido y aún no recreado) es la señal
// obvia, pero no detecta la recreación atómica: si el pool se destruye y se
// recrea con el MISMO nombre entre dos listados, nunca aparece ausente. Para
// ese caso se compara el GUID (identificador estable de ZFS, no cambia con
// export/import pero sí al crear un pool nuevo): si el nombre persiste con
// un GUID distinto al último visto, es un pool distinto.
func (c *ZpoolCollector) expireTTLVals(pools []model.Pool) {
	c.forgetMu.Lock()
	forget := c.forget
	c.forget = nil
	c.forgetMu.Unlock()
	present := map[string]string{} // nombre -> guid (puede ser "" si no se leyó)
	for i := range pools {
		present[pools[i].Name] = pools[i].GUID
	}
	drop := func(name string) {
		delete(c.ttlVals, name)
		for _, k := range []string{"props:", "compress:", "trim:"} {
			delete(c.lastPropsAt, k+name)
		}
	}
	for name := range forget {
		drop(name)
	}
	if c.lastGUID == nil {
		c.lastGUID = map[string]string{}
	}
	for name := range c.ttlVals {
		guid, stillPresent := present[name]
		recreated := stillPresent && guid != "" && c.lastGUID[name] != "" && guid != c.lastGUID[name]
		if !stillPresent || recreated {
			drop(name)
		}
	}
	// Pools que ya no existen tampoco necesitan seguir recordando su GUID.
	for name := range c.lastGUID {
		if _, ok := present[name]; !ok {
			delete(c.lastGUID, name)
		}
	}
	for name, guid := range present {
		if guid != "" {
			c.lastGUID[name] = guid
		}
	}
}

// Name implementa Collector.
func (c *ZpoolCollector) Name() string { return "zpool" }

// RefreshSoon pide una recolecta inmediata al bucle Run (tras una mutación
// como autotrim). No bloquea; si ya hay una petición pendiente, se descarta
// (debounce). La recolecta la ejecuta la propia goroutine de Run, así que no
// hay concurrencia sobre la caché.
func (c *ZpoolCollector) RefreshSoon() {
	select {
	case c.refreshCh <- struct{}{}:
	default:
	}
}

// Refresh pide una recolecta completa y espera a que termine (o a que venza
// ctx). Los handlers de mutaciones lo llaman antes de responder: la UI vuelve
// a pedir la lista en cuanto recibe la respuesta y así ya ve el pool, el
// dataset o el snapshot nuevo en vez de la caché anterior.
func (c *ZpoolCollector) Refresh(ctx context.Context) {
	done := make(chan struct{})
	c.refreshMu.Lock()
	c.refreshWaiters = append(c.refreshWaiters, done)
	c.refreshMu.Unlock()
	c.RefreshSoon()
	select {
	case <-done:
	case <-c.stopped:
	case <-ctx.Done():
	}
}

// takeRefreshWaiters devuelve las esperas registradas hasta ahora. Run las
// toma ANTES de recolectar: una espera que llega durante la recolecta deja su
// aviso en refreshCh y la atiende la pasada siguiente, que ya ve su cambio.
func (c *ZpoolCollector) takeRefreshWaiters() []chan struct{} {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	w := c.refreshWaiters
	c.refreshWaiters = nil
	return w
}

// Run — bucle con ticker dinamico: full collect con UI abierta, heartbeat
// ligero con UI cerrada, y backoff tras 3 fallos seguidos.
// reprograma — deja el ticker en el intervalo que toca y mantiene al día la
// marca de fuente stale.
//
// Es UN solo sitio a propósito: antes el tick periódico y el refresco bajo
// demanda reprogramaban el ticker cada uno por su cuenta, y solo el primero
// sabía del backoff. Dos sitios decidiendo lo mismo es exactamente cómo
// aparecieron #312, #316, #318, #320, #324, #326, #328 y #329, y aquí el gate
// que cortaba la rama del refresco no lo cazaba ningún test porque esa rama no
// tenía con qué compararse.
func (c *ZpoolCollector) reprograma(t *time.Ticker, r *ritmoZpool) {
	espera := r.tras(c.fails, c.presenceFn() > 0)
	if c.fails >= zpoolFailsStale {
		if !c.stale {
			log.Printf("zpool: fuente stale tras %d fallos; se reintenta cada %s",
				c.fails, espera)
		}
		c.stale = true
	} else {
		c.stale = false
	}
	t.Reset(espera)
}

// ritmoZpool — decide cada cuánto vuelve a sondear el colector. Va aparte del
// bucle, sin relojes ni procesos, para poder probar la SECUENCIA entera: el
// defecto de #332 no estaba en ningún paso suelto sino en el orden de varios
// (fallar, recuperarse, volver a fallar).
type ritmoZpool struct {
	activo, alerta, max time.Duration
	backoff             time.Duration // 0 = no hay backoff en curso
}

func nuevoRitmoZpool(activo, alerta, max time.Duration) *ritmoZpool {
	return &ritmoZpool{activo: activo, alerta: alerta, max: max}
}

// base — intervalo normal, según haya alguien con la UI abierta (#126).
func (r *ritmoZpool) base(hayUI bool) time.Duration {
	if hayUI {
		return r.activo
	}
	return r.alerta
}

// tras — cuánto esperar hasta el siguiente sondeo, visto el número de fallos
// seguidos que lleva.
//
// Con la fuente caída dobla desde el intervalo normal hasta el tope. En cuanto
// una pasada sale bien el backoff se OLVIDA, y eso es justo lo que faltaba:
// antes la variable del bucle solo se asignaba al entrar en el backoff, nunca
// al salir, así que crecía durante toda la vida del proceso. El primer episodio
// de fallos subía 120s → 240s → 300s, y cualquier episodio posterior arrancaba
// ya en el tope, con lo que notar que ZFS había vuelto costaba 5 minutos en vez
// de 2 (#332).
func (r *ritmoZpool) tras(fallos int, hayUI bool) time.Duration {
	if fallos < zpoolFailsStale {
		r.backoff = 0
		return r.base(hayUI)
	}
	if r.backoff == 0 {
		r.backoff = r.base(hayUI)
	}
	r.backoff = min(2*r.backoff, r.max)
	return r.backoff
}

func (c *ZpoolCollector) Run(ctx context.Context) {
	defer func() {
		close(c.stopped)
		for _, w := range c.takeRefreshWaiters() {
			close(w)
		}
	}()
	// Primera pasada completa para llenar la caché antes de que nadie abra la UI.
	if err := c.fullCollect(ctx); err != nil {
		log.Printf("zpool: %v", err)
		c.fails++
	}
	go c.runHistory(ctx)

	r := c.ritmo
	if r == nil {
		r = nuevoRitmoZpool(c.activeInterval, c.alertInterval, zpoolMaxBackoff)
	}
	t := time.NewTicker(r.base(false))
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.refreshCh:
			// Refresco bajo demanda (mutacion reciente): recolecta completa y
			// reinicia el tick periodico desde este momento.
			waiters := c.takeRefreshWaiters()
			if err := c.fullCollect(ctx); err != nil {
				log.Printf("zpool refresh: %v", err)
				c.fails++
			} else {
				c.fails = 0
			}
			for _, w := range waiters {
				close(w)
			}
			c.reprograma(t, r)
		case <-t.C:
			active := c.presenceFn() > 0
			var err error
			if active || time.Since(c.lastFull) >= c.idleInterval {
				err = c.fullCollect(ctx)
				if err == nil {
					c.lastFull = time.Now()
				}
			} else {
				err = c.lightCollect(ctx)
			}
			if err != nil {
				log.Printf("zpool: %v", err)
				c.fails++
			} else {
				c.fails = 0
			}
			c.reprograma(t, r)
		}
	}
}

// Pools — caché de pools (copia defensiva).
func (c *ZpoolCollector) Pools() []model.Pool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return model.ClonePools(c.pools)
}

// Datasets — caché de datasets.
func (c *ZpoolCollector) Datasets() []model.Dataset {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]model.Dataset, len(c.datasets))
	copy(out, c.datasets)
	return out
}

// SnapshotGroups — snapshots agrupados por dataset, más recientes primero.
func (c *ZpoolCollector) SnapshotGroups() []model.SnapGroup {
	c.mu.RLock()
	defer c.mu.RUnlock()
	byDS := map[string][]model.Snapshot{}
	order := []string{}
	for _, s := range c.snaps {
		ds, _, _ := strings.Cut(s.Full, "@")
		if _, ok := byDS[ds]; !ok {
			order = append(order, ds)
		}
		byDS[ds] = append(byDS[ds], s)
	}
	sort.Strings(order)
	out := make([]model.SnapGroup, 0, len(order))
	for _, ds := range order {
		snaps := byDS[ds]
		sort.Slice(snaps, func(i, j int) bool { return snaps[i].Ts.After(snaps[j].Ts) })
		out = append(out, model.SnapGroup{Dataset: ds, Snaps: snaps})
	}
	return out
}

// collectOnce — una pasada completa: list → status por pool → datasets → snapshots.
// El historial de cada pool lo lee runHistory en su propia goroutine.
func (c *ZpoolCollector) fullCollect(ctx context.Context) error {
	pools, err := c.listPools(ctx)
	if err != nil {
		return err
	}
	c.expireTTLVals(pools)
	now := time.Now()
	for i := range pools {
		c.fillStatus(ctx, &pools[i]) // tolerante: degrada, no falla la pasada
		c.fillTrim(ctx, &pools[i], now)
		c.fillCompressRatio(ctx, &pools[i], now)
		c.fillPoolProps(ctx, &pools[i], now)
		c.resolveVdevPaths(ctx, &pools[i])
	}
	datasets, err := c.listDatasets(ctx)
	if err != nil {
		return err
	}
	snaps, err := c.listSnapshots(ctx)
	if err != nil {
		return err
	}

	c.applyVdevErrDeltas(pools)

	c.mu.Lock()
	c.pools = pools
	c.datasets = datasets
	c.snaps = snaps
	c.mu.Unlock()
	c.kickHistory()

	c.publishChanges(pools)
	if c.al != nil {
		c.al.EvaluatePools(ctx, pools)
	}
	c.persistSeries(ctx, pools)
	return nil
}

// lightCollect — heartbeat con la UI cerrada: solo list + status + alertas.
// No ejecuta datasets, snapshots, historial ni series, reduciendo el numero de
// comandos sudo a lo estrictamente necesario para alertas (#126).
func (c *ZpoolCollector) lightCollect(ctx context.Context) error {
	pools, err := c.listPools(ctx)
	if err != nil {
		return err
	}
	// Mismo olvido que fullCollect (issue #197): si un pool se destruye y se
	// recrea con el mismo nombre por CLI directo mientras la UI está cerrada,
	// sin esto el nuevo pool heredaría el autotrim/compressratio/TRIM del
	// anterior hasta la próxima recolecta completa.
	c.expireTTLVals(pools)
	for i := range pools {
		c.fillStatus(ctx, &pools[i])
		c.resolveVdevPaths(ctx, &pools[i])
		c.applyTTLVals(&pools[i])
	}
	c.applyVdevErrDeltas(pools)

	c.mu.Lock()
	c.pools = pools
	c.mu.Unlock()

	c.publishChanges(pools)
	if c.al != nil {
		c.al.EvaluatePools(ctx, pools)
	}
	return nil
}

// listPools — 'zpool list -Hp' con columnas explícitas por nombre. Incluye
// "guid" (gratis, mismo comando): identifica el pool aunque se destruya y se
// recree con el mismo nombre (issue #197).
func (c *ZpoolCollector) listPools(ctx context.Context) ([]model.Pool, error) {
	out, err := executil.Run(ctx, 10*time.Second, "zpool", "list", "-Hp",
		"-o", "name,size,alloc,fragmentation,health,guid")
	if err != nil {
		return nil, err
	}
	pools := []model.Pool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 5 {
			log.Printf("zpool list: línea con %d campos (esperaba 5): %q", len(f), line)
			continue
		}
		p := model.Pool{
			Name:       f[0],
			TotalBytes: parseUint(f[1]),
			UsedBytes:  parseUint(f[2]),
			FragPct:    parsePct(f[3]),
			Status:     f[4],
			Scrub:      model.ScrubInfo{State: "none"},
			Vdevs:      []model.Vdev{},
		}
		if len(f) >= 6 {
			p.GUID = f[5]
		}
		pools = append(pools, p)
	}
	return pools, nil
}

// fillPoolProps — propiedades del pool autotrim y checkpoint
// ('zpool get -Hp -o property,value autotrim,checkpoint <pool>').
// checkpoint vale "-" cuando no hay checkpoint activo.
// Estas propiedades cambian muy poco: se cachean con TTL para reducir sudo.
func (c *ZpoolCollector) fillPoolProps(ctx context.Context, p *model.Pool, now time.Time) {
	key := "props:" + p.Name
	v := c.ttl(p.Name)
	if time.Since(c.lastPropsAt[key]) < propTTL {
		p.Autotrim = v.autotrim
		return
	}
	// El checkpoint no se lee aquí: la propiedad 'checkpoint' es el espacio
	// que ocupa ("-" si 0, también mientras se descarta); su existencia la da
	// 'zpool status' en cada pasada (fillStatus).
	out, err := executil.Run(ctx, 5*time.Second, "zpool", "get", "-Hp",
		"-o", "property,value", "autotrim", p.Name)
	if err != nil {
		p.Autotrim = v.autotrim
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "autotrim":
			p.Autotrim = f[1] == "on"
		}
	}
	v.autotrim = p.Autotrim
	c.lastPropsAt[key] = now
}

// runHistory relee 'zpool history' tras cada recolecta completa (aviso por
// historyCh), con el mismo TTL por pool de siempre, pero en su propia
// goroutine: en pools grandes tarda decenas de segundos (o hasta
// historyTimeout) y, dentro de Run, retrasaría las recolectas que esperan
// las mutaciones. historyAt solo lo toca esta goroutine; history va bajo mu.
func (c *ZpoolCollector) runHistory(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.historyCh:
			c.refreshHistory(ctx)
		}
	}
}

// kickHistory avisa a runHistory sin bloquear (si ya hay un aviso pendiente,
// basta con ese).
func (c *ZpoolCollector) kickHistory() {
	select {
	case c.historyCh <- struct{}{}:
	default:
	}
}

// refreshHistory — una pasada: pools con el TTL vencido y olvido de los que
// ya no existen.
func (c *ZpoolCollector) refreshHistory(ctx context.Context) {
	c.forgetMu.Lock()
	marked, all := c.historyForget, c.historyForgetAll
	c.historyForget, c.historyForgetAll = nil, false
	c.forgetMu.Unlock()
	if c.historyGUID == nil {
		c.historyGUID = map[string]string{}
	}
	pools := c.Pools()
	for i := range pools {
		name, guid := pools[i].Name, pools[i].GUID
		if ctx.Err() != nil {
			// Las marcas que no se atendieron siguen para la próxima pasada.
			for _, p := range pools[i:] {
				if all || marked[p.Name] {
					c.ForgetPoolHistory(p.Name)
				}
			}
			return
		}
		// Mismo nombre con otro GUID: el pool se destruyó y se recreó. El
		// historial del anterior se retira ya, aunque la relectura falle.
		if old := c.historyGUID[name]; old != "" && guid != "" && old != guid {
			c.mu.Lock()
			delete(c.history, name)
			c.mu.Unlock()
			delete(c.historyAt, name)
		}
		// TTL por pool: el historial solo cambia cuando alguien ejecuta
		// comandos, y en pools grandes la lectura cuesta segundos/cientos
		// de MB de salida. Se relee antes solo si la app ha tocado el pool.
		if !all && !marked[name] && time.Since(c.historyAt[name]) < historyTTL {
			continue
		}
		if h := c.fetchHistory(ctx, name); h != nil {
			c.mu.Lock()
			c.history[name] = h
			c.mu.Unlock()
			c.historyAt[name] = time.Now()
			if guid != "" {
				c.historyGUID[name] = guid
			}
		}
	}
	// Olvida historiales de pools que ya no existen (la caché de pools puede
	// haber cambiado mientras se leían los historiales: se consulta de nuevo).
	current := map[string]bool{}
	for _, p := range c.Pools() {
		current[p.Name] = true
	}
	c.mu.Lock()
	for name := range c.history {
		if !current[name] {
			delete(c.history, name)
		}
	}
	c.mu.Unlock()
	for name := range c.historyAt {
		if !current[name] {
			delete(c.historyAt, name)
		}
	}
	for name := range c.historyGUID {
		if !current[name] {
			delete(c.historyGUID, name)
		}
	}
}

// fetchHistory — 'zpool history -i <pool>' parseado EN STREAMING (nil si
// falla; se conserva la caché anterior). La salida puede ser enorme (275 MB
// en bigtank): nunca se carga entera en memoria — pipe + ring buffer de
// historyKeep entradas. Timeout generoso porque el kernel tarda ~20 s en
// volcar historiales grandes; si expira, nil y se reintenta en otro tick.
func (c *ZpoolCollector) fetchHistory(ctx context.Context, pool string) []model.HistoryEntry {
	cctx, cancel := context.WithTimeout(ctx, historyTimeout)
	defer cancel()
	cmd := executil.NewCommand(cctx, "zpool", "history", "-i", pool)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil
	}
	if err := cmd.Start(); err != nil {
		return nil
	}
	entries := parseHistoryStream(stdout)
	_ = cmd.Wait()
	if cctx.Err() != nil {
		return nil
	}
	return entries
}

// History — caché del historial del pool (más reciente primero).
func (c *ZpoolCollector) History(name string) []model.HistoryEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.history[name]
	out := make([]model.HistoryEntry, 0, len(src))
	for i := len(src) - 1; i >= 0; i-- {
		out = append(out, src[i])
	}
	return out
}

// fillCompressRatio — compressratio del dataset raíz del pool como ratio del pool.
// Propiedad estable: se cachea con TTL para reducir llamadas a zfs get.
func (c *ZpoolCollector) fillCompressRatio(ctx context.Context, p *model.Pool, now time.Time) {
	key := "compress:" + p.Name
	v := c.ttl(p.Name)
	if time.Since(c.lastPropsAt[key]) < propTTL {
		p.CompRatio = v.compRatio
		return
	}
	out, err := executil.Run(ctx, 5*time.Second, "zfs", "get", "-Hp", "-o", "value",
		"compressratio", p.Name)
	if err != nil {
		p.CompRatio = v.compRatio
		return
	}
	s := strings.TrimSuffix(strings.TrimSpace(string(out)), "x")
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		p.CompRatio = n
	}
	v.compRatio = p.CompRatio
	c.lastPropsAt[key] = now
}

// --- zpool status: JSON (OpenZFS ≥2.2) con fallback a texto ---

type zpoolStatusJSON struct {
	Pools map[string]struct {
		Name  string `json:"name"`
		State string `json:"state"`
		// Vdevs — SOLO el árbol de datos. 'zpool status -j' excluye de aquí
		// los hijos con sesgo de asignación o marcados como log, y los
		// repuestos y el L2ARC ni siquiera cuelgan de la raíz: el escritor
		// los engancha al pool como objetos HERMANOS de 'vdevs'
		// (zpool_main.c, vdev_stats_nvlist y el ensamblado del final).
		// Sin leer esos hermanos, un SLOG o un repuesto no existe para la app.
		Vdevs     map[string]jsonVdev `json:"vdevs"`
		Logs      map[string]jsonVdev `json:"logs"`
		Special   map[string]jsonVdev `json:"special"`
		Dedup     map[string]jsonVdev `json:"dedup"`
		L2Cache   map[string]jsonVdev `json:"l2cache"`
		Spares    map[string]jsonVdev `json:"spares"`
		ScanStats *struct {
			Function      string       `json:"function"` // "SCRUB" | "RESILVER"
			State         string       `json:"state"`
			Percentage    float64      `json:"percentage"` // puede faltar en resilver
			ToExamine     string       `json:"to_examine"`
			Examined      string       `json:"examined"`
			PassStart     flexInt      `json:"pass_start"` // epoch
			TotalSecsLeft flexInt      `json:"total_secs_left"`
			Errors        nicenumCount `json:"errors"` // "1.02K" a partir de 1024 (#458)
			EndTime       string       `json:"end_time"`
			// RebuildStats - reconstrucciones secuenciales (zpool attach -s /
			// replace -s), una por vdev de primer nivel. No pasan por el scan
			// de DSL: con solo un rebuild en marcha, scan_stats no trae
			// function ni state, solo esto (#462).
			RebuildStats map[string]jsonRebuild `json:"rebuild_stats"`
		} `json:"scan_stats"`
		CheckpointStats *struct {
			State string `json:"state"` // "EXISTS" | "DISCARDING"
		} `json:"checkpoint_stats"`
	} `json:"pools"`
}

// jsonRebuild - una entrada de scan_stats.rebuild_stats. Muestra real de
// OpenZFS 2.4.4 en testdata/zpool_status_rebuild_active.json.
type jsonRebuild struct {
	State     string       `json:"state"` // "ACTIVE" | "CANCELED" | "COMPLETE"
	StartTime string       `json:"start_time"`
	EndTime   string       `json:"end_time"`
	Scanned   string       `json:"scanned"`
	ToScan    string       `json:"to_scan"`
	Errors    nicenumCount `json:"errors"`
}

type jsonVdev struct {
	Name     string `json:"name"`
	VdevType string `json:"vdev_type"`
	State    string `json:"state"`
	// Class — rol de asignación del vdev ("log" | "l2cache" | "spare" |
	// "special" | "dedup" | "hole"). Es lo ÚNICO que identifica un SLOG o un
	// vdev special: su vdev_type es 'disk' o 'mirror' como el de los datos.
	Class string              `json:"class"`
	Vdevs map[string]jsonVdev `json:"vdevs"`
	// Contadores de error. NO son enteros: zpool los pasa por zfs_nicenum
	// (base 1024) salvo con '-p', así que 1045 errores llegan como "1.02K".
	// Por eso son string y se parsean con parseHumanSize; con flexInt
	// cualquier valor abreviado se habría leído como cero.
	ReadErrors  string `json:"read_errors"`
	WriteErrors string `json:"write_errors"`
	CksumErrors string `json:"checksum_errors"`
}

// errCount — contador de error de zpool, abreviado o no ("0", "37", "1.02K").
// Devuelve 0 si no se reconoce: aquí un cero de más es preferible a inventar.
// vdevErrs — los tres contadores de error de un dispositivo.
type vdevErrs struct{ read, write, cksum uint64 }

// applyVdevErrDeltas — rellena el crecimiento de READ/WRITE/CKSUM de cada
// dispositivo respecto a la recolecta anterior (#254, paso 3).
//
// Por qué el delta y no el valor absoluto: los contadores son acumulativos
// desde el último 'zpool clear', así que un umbral sobre el absoluto deja una
// alerta encendida para siempre por un incidente de hace dos años. Lo que
// importa es si los errores están ocurriendo AHORA. Mismo criterio que el CRC
// de SMART (#250).
//
// Granularidad: sin '-p', zpool pasa los contadores por zfs_nicenum_format en
// base 1024, que imprime el entero EXACTO por debajo de 1024 y redondea a tres
// cifras por encima ('1.02K'). El delta es por tanto exacto justo en la banda
// que interesa, la del aviso temprano; pasados los mil errores el dispositivo
// ya está degradado y lo cuenta pool_status. Añadir '-p' no es gratis: cambia
// 18 campos del JSON, incluidas las fechas de scan_stats, que pasan a epoch.
//
// La identidad es el GUID del pool, no su nombre: un pool destruido y recreado
// con el mismo nombre (issue #197) no debe heredar los contadores del anterior
// y aparecer con un delta inventado.
func (c *ZpoolCollector) applyVdevErrDeltas(pools []model.Pool) {
	seen := make(map[string]bool)
	for pi := range pools {
		id := pools[pi].GUID
		if id == "" {
			id = "name:" + pools[pi].Name
		}
		for vi := range pools[pi].Vdevs {
			v := &pools[pi].Vdevs[vi]
			key := id + "/" + v.Dev
			cur := vdevErrs{v.ReadErrors, v.WriteErrors, v.CksumErrors}
			if prev, ok := c.prevVdevErrs[key]; ok {
				v.ReadRecent = errGrowth(cur.read, prev.read)
				v.WriteRecent = errGrowth(cur.write, prev.write)
				v.CksumRecent = errGrowth(cur.cksum, prev.cksum)
			}
			c.prevVdevErrs[key] = cur
			seen[key] = true
		}
	}
	// Podar dispositivos y pools que ya no están.
	for key := range c.prevVdevErrs {
		if !seen[key] {
			delete(c.prevVdevErrs, key)
		}
	}
}

// errGrowth — cuánto ha subido un contador. Un 'zpool clear' lo pone a cero,
// y eso no es un error nuevo: bajar no cuenta.
func errGrowth(cur, prev uint64) uint64 {
	if cur > prev {
		return cur - prev
	}
	return 0
}

func errCount(s string) uint64 {
	n, _ := parseHumanSize(s)
	return n
}

// nicenumCount — contador que zpool pasa por zfs_nicenum en base 1024 sin
// '-p': exacto por debajo de 1024 y abreviado por encima ("1.02K"). Es el
// caso de scan_stats.errors: con flexInt, un scrub con 1045 errores se leía
// como 0 y no levantaba scrub_errors (#458). Acepta también número JSON por
// si la salida viene con --json-int.
type nicenumCount uint64

// UnmarshalJSON implementa json.Unmarshaler (tolerante: no reconocido = 0).
func (n *nicenumCount) UnmarshalJSON(b []byte) error {
	*n = nicenumCount(errCount(strings.Trim(string(b), `"`)))
	return nil
}

// flexInt tolera números JSON como número o string ("0").
type flexInt int64

// UnmarshalJSON implementa json.Unmarshaler.
func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		*f = 0
		return nil // tolerante
	}
	*f = flexInt(n)
	return nil
}

// fillStatus rellena vdevs y scrub; intenta --json y cae a texto plano.
func (c *ZpoolCollector) fillStatus(ctx context.Context, p *model.Pool) {
	out, err := executil.Run(ctx, 15*time.Second, "zpool", "status", "--json", p.Name)
	if err == nil {
		if c.parseStatusJSON(out, p) {
			return
		}
	}
	out, err = executil.Run(ctx, 15*time.Second, "zpool", "status", p.Name)
	if err != nil {
		return
	}
	c.parseStatusText(string(out), p)
}

// parseStatusJSON — vía primaria. Devuelve false si el JSON no es reconocible.
func (c *ZpoolCollector) parseStatusJSON(out []byte, p *model.Pool) bool {
	var st zpoolStatusJSON
	if err := json.Unmarshal(out, &st); err != nil {
		return false
	}
	pj, ok := st.Pools[p.Name]
	if !ok {
		return false
	}
	if pj.State != "" {
		p.Status = pj.State
	}
	roles := map[string]bool{}
	p.RaidzVdevs = nil
	for _, root := range pj.Vdevs {
		c.walkVdev(root, "stripe", p, roles, false, false)
	}
	// Grupos auxiliares, hermanos de 'vdevs': se listan con su rol y quedan
	// fuera de 'roles', que es lo que decide la topología de datos. Van
	// después del árbol a propósito: el deduplicado de abajo se apoya en eso.
	dataVdevs := len(p.Vdevs)
	for _, g := range []struct {
		role string
		set  map[string]jsonVdev
	}{
		{"log", pj.Logs},
		{"special", pj.Special},
		{"dedup", pj.Dedup},
		{"cache", pj.L2Cache},
		{"spare", pj.Spares},
	} {
		for _, n := range sortedKeys(g.set) {
			c.walkVdev(g.set[n], g.role, p, roles, false, true)
		}
	}
	// Un repuesto que ya está sustituyendo a un disco aparece DOS veces: en
	// el árbol de datos, dentro de su contenedor 'spare-N', y otra vez en el
	// objeto 'spares' con estado INUSE. Se descarta la segunda. Un repuesto
	// compartido que trabaja para OTRO pool no está en este árbol, así que
	// conserva su única entrada y sigue viéndose.
	dedupeAuxVdevs(p, dataVdevs)
	p.Topo = topoFromRoles(roles)
	p.Checkpoint = pj.CheckpointStats != nil && pj.CheckpointStats.State == "EXISTS"
	if ss := pj.ScanStats; ss != nil {
		kind := "scrub"
		if ss.Function == "RESILVER" {
			kind = "resilver"
		}
		if strings.Contains(strings.ToUpper(ss.Function), "EXPAND") {
			kind = "expand" // RAID-Z expansion (lote D)
		}
		switch ss.State {
		case "DSS_SCANNING", "SCANNING":
			pct := ss.Percentage
			if pct == 0 {
				// resilver sin percentage: examined/to_examine ("34.0G"/"35.2T")
				if tot, ok := parseHumanSize(ss.ToExamine); ok && tot > 0 {
					if ex, ok2 := parseHumanSize(ss.Examined); ok2 {
						pct = float64(ex) * 100 / float64(tot)
					}
				}
			}
			eta := int64(ss.TotalSecsLeft)
			if eta == 0 && pct > 0.05 && ss.PassStart > 0 {
				// ETA por tasa media desde el inicio del pase
				elapsed := time.Now().Unix() - int64(ss.PassStart)
				if elapsed > 0 {
					eta = int64(float64(elapsed) * (100 - pct) / pct)
				}
			}
			info := model.ScrubInfo{State: "running", Kind: kind, Pct: pct,
				EtaSec: eta, Ts: time.Now().UTC(), Errors: int64(ss.Errors)}
			if n, ok := parseHumanSize(ss.Examined); ok {
				info.BytesDone = n
			}
			if n, ok := parseHumanSize(ss.ToExamine); ok {
				info.BytesTotal = n
			}
			p.Scrub = info
		case "DSS_FINISHED", "FINISHED":
			p.Scrub = model.ScrubInfo{State: "done", Kind: kind, Pct: 100,
				Ts: parseZfsTime(ss.EndTime), Errors: int64(ss.Errors)}
		}
		p.Scrub = preferScan(p.Scrub, rebuildScan(ss.RebuildStats))
	}
	return true
}

// rebuildScan - las reconstrucciones secuenciales como un scan "resilver",
// que es como las llama zpool status. Si hay alguna en marcha se suman sus
// bytes (dRAID puede tener varias); si no, la terminada más reciente. Las
// canceladas no se muestran, igual que un scrub cancelado.
func rebuildScan(rbs map[string]jsonRebuild) model.ScrubInfo {
	var act, done model.ScrubInfo
	var start time.Time
	for _, rb := range rbs {
		switch rb.State {
		case "ACTIVE":
			act.State, act.Kind = "running", "resilver"
			act.Errors += int64(rb.Errors)
			if n, ok := parseHumanSize(rb.Scanned); ok {
				act.BytesDone += n
			}
			if n, ok := parseHumanSize(rb.ToScan); ok {
				act.BytesTotal += n
			}
			if t := parseZfsTime(rb.StartTime); !t.IsZero() && (start.IsZero() || t.Before(start)) {
				start = t
			}
		case "COMPLETE":
			done = preferScan(done, model.ScrubInfo{State: "done", Kind: "resilver", Pct: 100,
				Ts: parseZfsTime(rb.EndTime), Errors: int64(rb.Errors)})
		}
	}
	if act.State == "" {
		return done
	}
	act.Ts = time.Now().UTC()
	if act.BytesTotal > 0 {
		act.Pct = float64(act.BytesDone) * 100 / float64(act.BytesTotal)
		if act.Pct > 100 {
			act.Pct = 100
		}
	}
	if !start.IsZero() && act.Pct > 0.05 && act.Pct < 100 {
		if el := time.Since(start).Seconds(); el > 0 {
			act.EtaSec = int64(el * (100 - act.Pct) / act.Pct)
		}
	}
	return act
}

// preferScan - cuál de dos scans enseñar cuando zpool informa de varios: el
// scan de DSL y los rebuilds van por separado, y tras un rebuild ZFS lanza un
// scrub por su cuenta, así que zpool status imprime dos líneas 'scan:' (#462).
// Uno en marcha gana a uno terminado; entre dos en marcha se queda el
// primero; entre dos terminados, el más reciente.
func preferScan(a, b model.ScrubInfo) model.ScrubInfo {
	ar, br := a.State == "running", b.State == "running"
	switch {
	case ar:
		return a
	case br:
		return b
	case b.State == "done" && (a.State != "done" || b.Ts.After(a.Ts)):
		return b
	case a.State == "":
		return b
	}
	return a
}

// parseHumanSize — tamaños de zpool status ("35.2T", "34.0G", "0B", "748K").
func parseHumanSize(s string) (uint64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" {
		return 0, false
	}
	mult := uint64(1)
	last := s[len(s)-1]
	if last < '0' || last > '9' {
		s = s[:len(s)-1]
		switch last {
		case 'B': // "0B": la letra es solo unidad
			mult = 1
			if len(s) > 0 && (s[len(s)-1] < '0' || s[len(s)-1] > '9') {
				return 0, false
			}
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		case 'P':
			mult = 1 << 50
		default:
			return 0, false
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return uint64(f * float64(mult)), true
}

// walkVdev recorre el árbol JSON de vdevs recogiendo discos hoja y roles.
// 'aux' marca que venimos de un subárbol auxiliar (class log/l2cache/spare/
// special/dedup): sus discos se listan, pero no cuentan para la topología.
// Los hijos de un contenedor 'replacing-N' se marcan Replacing: son la pareja
// viejo+nuevo de una sustitución en curso (el viejo desaparece al terminar).
func (c *ZpoolCollector) walkVdev(v jsonVdev, role string, p *model.Pool, roles map[string]bool, replacing, aux bool) {
	// Un vdev con 'class' es auxiliar (SLOG, L2ARC, spare, special, dedup):
	// se lista con su rol, pero queda FUERA de la topología de datos. Sin
	// esto un SLOG en espejo hacía que un pool stripe se reportase 'mirror'.
	if ar := auxRole(v.Class); ar != "" {
		aux = true
		role = ar
	}
	if t := vdevRole(v.Name, v.VdevType); t != "" && !aux && t != "spare" {
		// t == "spare" aquí es un contenedor 'spare-N' del árbol de datos
		// (el objeto 'spares' del pool llega con aux=true): agrupa el disco
		// que falla y el repuesto que lo cubre, y ninguno de los dos deja de
		// pertenecer al vdev de datos que los contiene.
		role = t
		roles[t] = true
		// Contenedor raidz ('raidz2-0'): objetivo de RAID-Z expansion.
		if strings.HasPrefix(t, "raidz") && reRaidzName.MatchString(v.Name) {
			p.RaidzVdevs = append(p.RaidzVdevs, v.Name)
		}
	}
	if strings.HasPrefix(v.Name, "replacing-") {
		replacing = true
	}
	if len(v.Vdevs) == 0 {
		if v.Name != p.Name && v.VdevType != "root" {
			p.Vdevs = append(p.Vdevs, model.Vdev{
				Dev:         baseName(v.Name),
				Role:        role,
				Status:      v.State,
				Replacing:   replacing,
				ReadErrors:  errCount(v.ReadErrors),
				WriteErrors: errCount(v.WriteErrors),
				CksumErrors: errCount(v.CksumErrors),
			})
		}
		return
	}
	// orden estable para la UI
	names := make([]string, 0, len(v.Vdevs))
	for n := range v.Vdevs {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		child := v.Vdevs[n]
		c.walkVdev(child, role, p, roles, replacing, aux)
	}
}

// --- Clasificación de vdevs ---
//
// OpenZFS expone tres piezas y cada una sirve para una cosa distinta
// (include/sys/fs/zfs.h, cmd/zpool/zpool_main.c):
//
//   - vdev_type: el tipo canónico (VDEV_TYPE_*): root, mirror, anymirror,
//     raidz, draid, replacing, spare, dspare, disk, file, log, l2cache,
//     missing, hole, indirect. El nivel de paridad NO viene aquí: un raidz2
//     se reporta como "raidz" a secas.
//   - class: el rol de asignación (log, l2cache, spare, special, dedup,
//     hole). Es lo único que identifica un SLOG o un vdev special.
//   - name: lo que imprime zpool_vdev_name() con VDEV_NAME_TYPE_ID
//     ('mirror-0', 'raidz2-0', 'draid2:4d:6c:1s-0'); de ahí sale la paridad.
//
// Clasificar con strings.Contains sobre nombre+tipo (como se hacía antes)
// mezclaba las tres cosas y era inseguro en ambos sentidos: una etiqueta de
// partición como 'mirror-de-fotos' inyectaba redundancia inexistente, y dRAID
// no encajaba en ninguna rama.

var (
	// reRaidzName — contenedor raidz ('raidz2-0'), objetivo de expansión.
	reRaidzName = regexp.MustCompile(`^raidz[123]-\d+$`)
	// reParity — nivel de paridad al principio de un nombre o tipo.
	reParity = regexp.MustCompile(`^(raidz|draid)([123])`)
)

// parityLevel — nivel de paridad de un contenedor raidz/draid. OpenZFS pone
// el tipo sin nivel ('raidz') y el nivel en el nombre ('raidz2-0'), pero se
// acepta también el nivel en el tipo por tolerancia con otras salidas. Sin
// nivel legible se asume 1: es la suposición conservadora y sigue siendo
// redundancia, que es lo que importa para no dar consejos peligrosos.
func parityLevel(kind, vtype, name string) string {
	for _, s := range []string{vtype, name} {
		if m := reParity.FindStringSubmatch(s); m != nil && m[1] == kind {
			return kind + m[2]
		}
	}
	return kind + "1"
}

// vdevRole clasifica un vdev CONTENEDOR por su tipo canónico. Devuelve "" para
// las hojas (disk, file) y para los contenedores que no aportan topología
// (root, replacing, missing, hole, indirect).
func vdevRole(name, vtype string) string {
	switch vtype {
	case "mirror", "anymirror":
		return "mirror"
	case "raidz", "raidz1", "raidz2", "raidz3":
		return parityLevel("raidz", vtype, name)
	case "draid", "draid1", "draid2", "draid3":
		return parityLevel("draid", vtype, name)
	case "spare", "dspare":
		return "spare"
	case "log":
		return "log"
	case "l2cache":
		return "cache"
	case "":
		// Fallback de texto: no hay vdev_type, solo el nombre de la columna
		// NAME. Se exige forma de contenedor antes de clasificar.
		if !model.IsContainerVdevName(name) {
			return ""
		}
		return roleFromContainerName(name)
	}
	return ""
}

// roleFromContainerName — rol a partir de un nombre YA validado como
// contenedor por model.IsContainerVdevName.
func roleFromContainerName(name string) string {
	switch {
	case strings.HasPrefix(name, "raidz"):
		return parityLevel("raidz", "", name)
	case strings.HasPrefix(name, "draid"):
		return parityLevel("draid", "", name)
	case strings.HasPrefix(name, "mirror"), strings.HasPrefix(name, "anymirror"):
		return "mirror"
	case strings.HasPrefix(name, "spare"):
		return "spare"
	}
	return ""
}

// auxRole — rol de un vdev auxiliar según su 'class'. Un vdev auxiliar NO
// forma parte de la topología de datos: un SLOG en espejo no da ninguna
// redundancia a los datos del pool.
// sortedKeys — orden estable para la UI, igual que en walkVdev.
func sortedKeys(m map[string]jsonVdev) []string {
	out := make([]string, 0, len(m))
	for n := range m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// dedupeAuxVdevs descarta los dispositivos añadidos a partir de 'from' que ya
// estaban en la lista. Solo ocurre con un repuesto en uso en ESTE pool, que
// zpool reporta en el árbol y otra vez en la sección de repuestos.
func dedupeAuxVdevs(p *model.Pool, from int) {
	if from >= len(p.Vdevs) {
		return
	}
	seen := make(map[string]bool, from)
	for _, v := range p.Vdevs[:from] {
		seen[v.Dev] = true
	}
	out := p.Vdevs[:from]
	for _, v := range p.Vdevs[from:] {
		if seen[v.Dev] {
			continue
		}
		seen[v.Dev] = true
		out = append(out, v)
	}
	p.Vdevs = out
}

// textSectionRole — cabecera de sección de 'zpool status' en texto. El
// formato es "\t%s\t\n" para las clases de asignación y "\tcache"/"\tspares"
// para L2ARC y repuestos (zpool_main.c: print_class_vdevs, print_l2cache,
// print_spares). Ninguna lleva columna de estado, así que no casan con
// vdevLineRe: sin reconocerlas, el parser no se entera de que ha salido del
// árbol de datos y sigue atribuyendo el rol (y la redundancia) del último
// contenedor que vio.
func textSectionRole(line string) string {
	switch strings.TrimSpace(line) {
	case "logs":
		return "log"
	case "cache":
		return "cache"
	case "spares":
		return "spare"
	case "special":
		return "special"
	case "dedup":
		return "dedup"
	}
	return ""
}

func auxRole(class string) string {
	switch class {
	case "log":
		return "log"
	case "l2cache":
		return "cache"
	case "spare":
		return "spare"
	case "special":
		return "special"
	case "dedup":
		return "dedup"
	case "hole":
		return "hole"
	}
	return ""
}

// topoFromRoles — la topología del pool = el rol de DATOS "más fuerte".
// Los roles auxiliares nunca entran en este mapa.
func topoFromRoles(roles map[string]bool) string {
	for _, t := range []string{"raidz3", "draid3", "raidz2", "draid2", "raidz1", "draid1", "mirror"} {
		if roles[t] {
			return t
		}
	}
	return "stripe"
}

// zfsTimeLayouts — los formatos de fecha que emite zpool status, ya sin zona
// (ver parseZfsTime, que la quita antes).
//
// La salida de TEXTO usa ctime y no depende del idioma ('Sun Dec 13 17:56:43
// 2026'). La de JSON (-j) pasa por %c, que sí depende: con LC_ALL=C sale en 24
// horas y CON zona, y con en_US.UTF-8 en 12 horas con AM/PM. Como el daemon
// hereda el locale del sistema, durante un tiempo solo se parseó la primera y
// las fechas del JSON se daban por perdidas (#252). executil ya fuerza LC_ALL=C,
// así que la de 12 horas no debería aparecer; se acepta igual porque cuesta una
// línea y cubre a quien lance el binario a mano.
var zfsTimeLayouts = []string{
	"Mon Jan _2 15:04:05 2006",    // 24 horas
	"Mon Jan _2 03:04:05 PM 2006", // 12 horas con AM/PM
}

// zfsTimeZoneRe — la abreviatura de zona que %c intercala antes del año
// ('... 17:56:43 CET 2026'), o un desplazamiento numérico ('... +0100 2026').
// Exige tres letras o más para no confundirse con el AM/PM, que tiene dos.
var zfsTimeZoneRe = regexp.MustCompile(`\s+(?:[A-Za-z]{3,5}|[+-]\d{2}:?(?:\d{2})?)\s+(\d{4})$`)

// parseZfsTime devuelve la fecha de zpool status, o el valor cero si no se
// reconoce el formato.
//
// Antes devolvía time.Now() al fallar, que convertía "no sé leer esta fecha" en
// "el scrub terminó hace un instante": una respuesta verosímil, y por eso
// invisible durante versiones. El cero es honesto y la UI ya lo pinta como
// desconocido.
//
// La zona se descarta a propósito y la hora se interpreta como LOCAL. Son dos
// cosas: zpool escribe hora de pared del propio host, que es el mismo donde
// corre este proceso, así que la local es la respuesta correcta; y time.Parse
// solo sabe resolver una abreviatura si coincide con la zona local, de modo que
// un host en UTC leía 'CET' como una zona inventada con desplazamiento cero.
// Medido con TZ=UTC: "Sun Dec 13 17:56:43 CET 2026" salía como las 17:56 UTC en
// vez de las 16:56. El formato de texto, sin zona, tenía el mismo desfase desde
// siempre, porque time.Parse asume UTC.
// zfsTimeLoc — zona con la que se leen las fechas de zpool. nil = time.Local,
// que es lo que se usa en producción. Existe para que los tests fijen una zona
// sin reasignar time.Local, que es global y la leen las demás goroutines en
// cada time.Now(): con -race eso era una carrera (#402).
var zfsTimeLoc atomic.Pointer[time.Location]

func parseZfsTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	noZone := zfsTimeZoneRe.ReplaceAllString(s, " $1")
	for _, l := range zfsTimeLayouts {
		loc := zfsTimeLoc.Load()
		if loc == nil {
			loc = time.Local
		}
		if t, err := time.ParseInLocation(l, noZone, loc); err == nil {
			return t.UTC()
		}
	}
	log.Printf("zpool status: fecha en formato no reconocido: %q", s)
	return time.Time{}
}

// --- Fallback texto (OpenZFS <2.2, sin --json). Mejor esfuerzo documentado. ---

var (
	// vdevLineRe — fila de dispositivo de 'zpool status'. Los tres grupos
	// finales son READ/WRITE/CKSUM: se exige que el primero empiece por
	// dígito (como antes), pero no que sean enteros, porque zpool los
	// abrevia a partir de 1024 ("1.02K"). Los contenedores raidz/mirror
	// también los traen, pero solo se guardan los de las hojas.
	vdevLineRe = regexp.MustCompile(`^(\s+)(\S+)\s+(ONLINE|DEGRADED|FAULTED|UNAVAIL|OFFLINE|REMOVED)\s+(\d\S*)(?:\s+(\S+)(?:\s+(\S+))?)?`)
	// scrubDoneRe — fin de scan: "scrub repaired ...", "thorough scrub
	// repaired ...", "resilvered ..." y "resilvered (<vdev>) ..." (rebuild
	// secuencial), todos con "with %llu errors on <ctime>". Antes exigía
	// "scrub ", y el resilver terminado se quedaba sin errores ni fecha (#460).
	scrubDoneRe = regexp.MustCompile(`(?:scrub|resilvered) .* with (\d+) errors on (.+)$`)
	// scanRunningRe - scan en marcha. El rebuild secuencial lo imprime
	// print_rebuild_status_impl como "resilver (<vdev>) in progress since
	// <ctime>" (#462).
	scanRunningRe = regexp.MustCompile(`(?:scrub|resilver)(?: \([^)]*\))? in progress`)
	scrubPctRe    = regexp.MustCompile(`(\d+(?:\.\d+)?)%\s+done`)
	scrubEtaRe    = regexp.MustCompile(`(\d+):(\d{2}):(\d{2}) to go`)
	// reTrimVdev — estado de TRIM en la columna de un vdev HOJA de
	// 'zpool status -t'. Lo imprime print_status_trim() como
	// "  (%d%% trimmed%s)", donde el sufijo es ", started at <ctime>",
	// ", suspended, started at <ctime>" o ", completed at <ctime>".
	//
	// Sustituye a trimDoneRe y trimAmtRe, que buscaban 'trimmed ... with N
	// errors on ...' y '<tamaño> trimmed' en una línea 'scan:' que zpool no
	// imprime en ninguna versión (#278).
	reTrimVdev = regexp.MustCompile(
		`\((\d+)% trimmed(?:, (suspended, started at|started at|completed at) ([^)]*))?\)`)

	// Progreso de un scan. OpenZFS cambió la forma de estas líneas en 2.2 y
	// hay que distinguirlas, porque la cifra pegada a la palabra significa
	// cosas distintas en cada una (issue #276):
	//
	//   2.0/2.1:  "3.61T scanned at 150M/s, 8.02T issued at 200M/s, 16.0T total"
	//   2.2+:     "3.61T / 16.0T scanned at 150M/s, 8.02T / 15.9T issued at 200M/s"
	//
	// Buscar "<tamaño> scanned" sin anclar devuelve lo examinado en la
	// primera y el TOTAL en la segunda, que es cuando la tarjeta acaba
	// diciendo que ha escaneado más bytes de los que tiene el pool.
	//
	// Se toman siempre las dos mismas cantidades que la vía JSON, examinado
	// (pss_examined) y total (pss_to_examine), para que un mismo pool no
	// reporte cosas distintas según la versión de ZFS que lo sirva.
	scanPairRe  = regexp.MustCompile(`([\d.]+[KMGTPE]?B?)\s*/\s*([\d.]+[KMGTPE]?B?)\s+scanned`)
	scanOldRe   = regexp.MustCompile(`([\d.]+[KMGTPE]B?|\d+B)\s+scanned`)
	scanTotalRe = regexp.MustCompile(`([\d.]+[KMGTPE]B?|\d+B)\s+total`)
	// Expansión de un raidz, con el mismo problema. Formas reales:
	//   expansión (2.3+):  "2.40T / 5.26T copied at 180M/s, 45.67% done"
	//   removal:           "2.40T copied out of 5.26T at 180M/s, 45.67% done"
	copiedPairRe = regexp.MustCompile(`([\d.]+[KMGTPE]?B?)\s*/\s*([\d.]+[KMGTPE]?B?)\s+copied`)
	copiedOutRe  = regexp.MustCompile(`([\d.]+[KMGTPE]?B?)\s+copied out of\s+([\d.]+[KMGTPE]?B?)`)
)

// scanBytes — examinado y total de una línea de progreso, en cualquiera de los
// dos formatos. El segundo valor es 0 cuando la línea no lo trae.
func scanBytes(line string) (done, total uint64) {
	if m := scanPairRe.FindStringSubmatch(line); m != nil {
		done, _ = parseHumanSize(m[1])
		total, _ = parseHumanSize(m[2])
		return done, total
	}
	if m := scanOldRe.FindStringSubmatch(line); m != nil {
		done, _ = parseHumanSize(m[1])
		// El total del formato viejo va al final de la misma línea; el valor
		// de "issued" que hay en medio es otra cantidad y no sirve de total.
		if mt := scanTotalRe.FindStringSubmatch(line); mt != nil {
			total, _ = parseHumanSize(mt[1])
		}
	}
	return done, total
}

// copiedBytes — lo mismo para la línea de expansión o de removal.
func copiedBytes(line string) (done, total uint64) {
	if m := copiedOutRe.FindStringSubmatch(line); m != nil {
		done, _ = parseHumanSize(m[1])
		total, _ = parseHumanSize(m[2])
		return done, total
	}
	if m := copiedPairRe.FindStringSubmatch(line); m != nil {
		done, _ = parseHumanSize(m[1])
		total, _ = parseHumanSize(m[2])
	}
	return done, total
}

// parseStatusText — parseo defensivo del formato clásico de 'zpool status'.
func (c *ZpoolCollector) parseStatusText(out string, p *model.Pool) {
	roles := map[string]bool{}
	curRole := "stripe"
	inConfig := false
	inAux := false        // ya se ha visto una cabecera de sección (logs, cache…)
	replIndent := -1      // indentación del contenedor 'replacing-N' activo (-1 = no)
	progresoScan := false // las líneas que siguen son del scan en marcha que se muestra
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "config:") {
			inConfig = true
			continue
		}
		if inConfig {
			if r := textSectionRole(line); r != "" {
				curRole = r
				inAux = true
				replIndent = -1
				continue
			}
			m := vdevLineRe.FindStringSubmatch(line)
			if m != nil {
				indent, name, state := len(m[1]), m[2], m[3]
				if strings.HasPrefix(name, "replacing-") {
					replIndent = indent
					continue
				}
				replacing := replIndent >= 0 && indent > replIndent
				if replIndent >= 0 && indent <= replIndent {
					replIndent = -1
				}
				if r := vdevRole(name, ""); r != "" {
					// Dentro de una sección auxiliar el contenedor se salta
					// sin tocar ni el rol ni la topología: un SLOG en espejo
					// no da redundancia a los datos.
					if inAux {
						continue
					}
					// 'spare-N' dentro del árbol de datos es transparente:
					// agrupa el disco que falla y el repuesto que lo cubre,
					// y los dos siguen siendo miembros del vdev de datos que
					// los contiene. Sin esto el rol 'spare' se quedaba
					// pegado también a los discos listados DESPUÉS.
					if r == "spare" {
						continue
					}
					curRole = r
					roles[r] = true
					if strings.HasPrefix(r, "raidz") && reRaidzName.MatchString(name) {
						p.RaidzVdevs = append(p.RaidzVdevs, name)
					}
					continue
				}
				if name == p.Name {
					continue
				}
				p.Vdevs = append(p.Vdevs, model.Vdev{
					Dev:         baseName(name),
					Role:        curRole,
					Status:      state,
					Replacing:   replacing,
					ReadErrors:  errCount(m[4]),
					WriteErrors: errCount(m[5]),
					CksumErrors: errCount(m[6]),
				})
			}
		}
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "checkpoint:") {
			// "checkpoint: created <fecha>, consumes <tamaño>" | "checkpoint: discarding"
			p.Checkpoint = !strings.Contains(t, "discarding")
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "scan:") {
			// Puede haber varias líneas 'scan:' (scan de DSL + rebuilds):
			// cada una se lee aparte y se queda la que diga preferScan. Las
			// líneas de progreso que siguen solo cuentan si son de esa.
			prev := p.Scrub
			p.Scrub = model.ScrubInfo{}
			c.parseScanLine(line, p)
			nuevo := p.Scrub
			p.Scrub = preferScan(prev, nuevo)
			progresoScan = nuevo.State == "running" && prev.State != "running"
		} else if progresoScan {
			// la línea de progreso va separada del 'scan:' en algunos formatos
			if m := scrubPctRe.FindStringSubmatch(line); m != nil {
				p.Scrub.Pct, _ = strconv.ParseFloat(m[1], 64)
			}
			if m := scrubEtaRe.FindStringSubmatch(line); m != nil {
				h, _ := strconv.Atoi(m[1])
				mi, _ := strconv.Atoi(m[2])
				se, _ := strconv.Atoi(m[3])
				p.Scrub.EtaSec = int64(h*3600 + mi*60 + se)
			}
			if done, total := scanBytes(line); done > 0 || total > 0 {
				p.Scrub.BytesDone = done
				p.Scrub.BytesTotal = total
			}
			if done, total := copiedBytes(line); done > 0 || total > 0 {
				p.Scrub.BytesDone = done
				p.Scrub.BytesTotal = total
			}
		}
	}
	p.Topo = topoFromRoles(roles)
}

// fillTrim — progreso de TRIM ('zpool status -t <pool>'; la salida normal no
// lo muestra). Solo rellena Scrub si el pool no tiene scrub/resilver en curso
// (el scan de datos manda sobre el trim en la representación unificada).
// Se ejecuta con TTL: reduce llamadas sudo cuando no hay trim activo.
func (c *ZpoolCollector) fillTrim(ctx context.Context, p *model.Pool, now time.Time) {
	key := "trim:" + p.Name
	v := c.ttl(p.Name)
	// Sin lectura nueva se repite el último estado de TRIM, salvo que haya
	// un scrub/resilver en curso (manda, como en parseTrimStatus).
	reuse := func() {
		if v.trim != nil && p.Scrub.State != "running" {
			p.Scrub = *v.trim
		}
	}
	if time.Since(c.lastPropsAt[key]) < trimTTL {
		reuse()
		return
	}
	out, err := executil.Run(ctx, 15*time.Second, "zpool", "status", "-t", p.Name)
	if err != nil {
		reuse()
		return
	}
	c.parseTrimStatus(string(out), p)
	v.trim = nil
	if p.Scrub.Kind == "trim" {
		st := p.Scrub
		v.trim = &st
	}
	c.lastPropsAt[key] = now
}

// trimFromStatus — estado de TRIM del pool a partir de 'zpool status -t'.
//
// El trim NO es un scan: pool_scan_func_t solo tiene NONE, SCRUB, RESILVER y
// ERRORSCRUB, y el estado del trim va POR DISPOSITIVO HOJA, en el bloque de
// config, impreso por print_status_trim() de cmd/zpool/zpool_main.c:
//
//	(45% trimmed, started at Wed Aug 13 02:00:00 2025)
//	(45% trimmed, suspended, started at Wed Aug 13 02:00:00 2025)
//	(100% trimmed, completed at Sun Jul  5 00:24:56 2026)
//	(trim unsupported)   (untrimmed)   (trimming)   <- la última, sin -t
//
// Esas son TODAS las cadenas con "trim" del fichero, en 2.1, 2.2, 2.3 y master.
// Antes se buscaba 'scan: trim in progress' y 'scan: trimmed ... with N errors',
// que no las imprime ninguna versión, así que el trim no se veía nunca (#278).
//
// Como el trim va por dispositivo y los discos acaban en momentos distintos, el
// porcentaje del pool es el MÍNIMO de las hojas que siguen trimando: es la
// respuesta honesta para una barra de progreso, porque el pool no ha terminado
// hasta que termina el último.
//
// Esta salida no trae ni bytes ni estimación, así que BytesDone y EtaSec se
// quedan a cero en vez de inventarse. Tampoco trae errores: los "errores" de un
// trim no son errores de datos y alerts.go ya excluye kind "trim".
func trimFromStatus(out string) (model.ScrubInfo, bool) {
	minPct := -1.0
	activos := 0
	for _, line := range strings.Split(out, "\n") {
		m := reTrimVdev.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		// Un trim TERMINADO no se publica: ScrubInfo es el estado del scan del
		// pool, y un (100% trimmed, completed at Jul 5) taparía para siempre el
		// último scrub, que es de diciembre. Mientras el trim no tenga campo
		// propio, solo ocupa ese hueco MIENTRAS corre.
		if strings.HasPrefix(m[2], "completed") {
			continue
		}
		pct, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			continue
		}
		// 'suspended, started at' cuenta como en curso, igual que un scrub en
		// pausa (#276): un trim a medias que desaparece de la vista es peor que
		// uno parado que se ve parado.
		activos++
		if minPct < 0 || pct < minPct {
			minPct = pct
		}
	}
	if activos == 0 {
		return model.ScrubInfo{}, false
	}
	return model.ScrubInfo{
		State: "running", Kind: "trim", Pct: minPct, Ts: time.Now().UTC(),
	}, true
}

// parseTrimStatus — vuelca en p.Scrub el trim en curso, si lo hay. Un
// scrub/resilver en marcha manda: en la representación unificada el scan de
// datos es más importante que el trim.
func (c *ZpoolCollector) parseTrimStatus(out string, p *model.Pool) {
	st, ok := trimFromStatus(out)
	if !ok || p.Scrub.State == "running" {
		return
	}
	p.Scrub = st
}

// parseScanLine interpreta la línea 'scan:' del estado.
func (c *ZpoolCollector) parseScanLine(line string, p *model.Pool) {
	switch {
	case strings.Contains(line, "expansion in progress"):
		// RAID-Z expansion (OpenZFS ≥ 2.3): la relocalización de bloques
		// avanza como un scan con % y ETA (misma representación unificada).
		p.Scrub = model.ScrubInfo{State: "running", Kind: "expand", Ts: time.Now().UTC()}
		if m := scrubPctRe.FindStringSubmatch(line); m != nil {
			p.Scrub.Pct, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := scrubEtaRe.FindStringSubmatch(line); m != nil {
			h, _ := strconv.Atoi(m[1])
			mi, _ := strconv.Atoi(m[2])
			se, _ := strconv.Atoi(m[3])
			p.Scrub.EtaSec = int64(h*3600 + mi*60 + se)
		}
	case strings.Contains(line, "expansion completed") || strings.Contains(line, "expanded "):
		// "expansion completed" no trae fecha en la línea: queda desconocida.
		p.Scrub = model.ScrubInfo{State: "done", Kind: "expand", Pct: 100}
	case scanRunningRe.MatchString(line) || strings.Contains(line, "scrub paused since"):
		// Un scrub en pausa sigue siendo un scrub a medias, con su
		// porcentaje y sus bytes, y la propia app sabe pausarlo
		// (POST /api/pools/{name}/scrub {"action":"pause"}). Sin esta rama
		// ninguna casaba, el estado se quedaba vacío y el scan desaparecía
		// de la vista como si no existiera (#276). No se le da un estado
		// propio porque la vía JSON tampoco lo distingue: ahí la pausa es
		// un SCANNING con scrub_pause distinto de cero.
		kind := "scrub"
		if strings.Contains(line, "resilver") {
			kind = "resilver"
		}
		p.Scrub = model.ScrubInfo{State: "running", Kind: kind, Ts: time.Now().UTC()}
		if m := scrubPctRe.FindStringSubmatch(line); m != nil {
			p.Scrub.Pct, _ = strconv.ParseFloat(m[1], 64)
		}
		if m := scrubEtaRe.FindStringSubmatch(line); m != nil {
			h, _ := strconv.Atoi(m[1])
			mi, _ := strconv.Atoi(m[2])
			se, _ := strconv.Atoi(m[3])
			p.Scrub.EtaSec = int64(h*3600 + mi*60 + se)
		}
	case strings.Contains(line, "scrub repaired") || strings.Contains(line, "scrub resilvered") || strings.Contains(line, "resilvered "):
		kind := "scrub"
		if strings.Contains(line, "resilver") {
			kind = "resilver"
		}
		// Sin Ts: igual que en trim, la fecha sale del regex o no se sabe.
		st := model.ScrubInfo{State: "done", Kind: kind, Pct: 100}
		if m := scrubDoneRe.FindStringSubmatch(line); m != nil {
			st.Errors, _ = strconv.ParseInt(m[1], 10, 64)
			st.Ts = parseZfsTime(m[2])
		}
		p.Scrub = st
	case strings.Contains(line, "none requested"):
		p.Scrub = model.ScrubInfo{State: "none"}
	}
}

// --- resolución de vdevs a dispositivos reales ---

// reUUID — nombres de vdev que son UUID (pools heredados que usan PARTUUID
// como nombre, p.ej. venidos de TrueNAS: zpool status muestra el UUID en vez
// de la ruta del dispositivo).
var reUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// resolveVdevPaths rellena Vdev.Path con la ruta real del dispositivo:
//   - nombre normal ('sdb1') → '/dev/sdb1' si existe.
//   - nombre UUID (pools heredados que usan PARTUUID, p.ej. TrueNAS) →
//     symlink /dev/disk/by-partuuid/<uuid>.
//   - nombre by-id ('nvme-XXXX', 'ata-XXXX-part1') → symlink /dev/disk/by-id/<nombre>.
//
// Si nada resuelve (disco retirado), Path queda "".
func (c *ZpoolCollector) resolveVdevPaths(_ context.Context, p *model.Pool) {
	for j := range p.Vdevs {
		p.Vdevs[j].Path = resolveDevPath(p.Vdevs[j].Dev)
	}
}

// resolveDevPath traduce el nombre de un vdev a su ruta /dev real ("" si no).
func resolveDevPath(dev string) string {
	candidates := []string{"/dev/" + dev}
	if reUUID.MatchString(dev) {
		candidates = append([]string{"/dev/disk/by-partuuid/" + strings.ToLower(dev)}, candidates...)
	} else {
		candidates = append(candidates, "/dev/disk/by-id/"+dev)
	}
	for _, cand := range candidates {
		if target, err := filepath.EvalSymlinks(cand); err == nil {
			if st, err := os.Stat(target); err == nil && st.Mode()&os.ModeDevice != 0 {
				return target
			}
		}
	}
	return ""
}

// --- datasets y snapshots ---

// listDatasets — 'zfs list -Hp -t filesystem,volume' con columnas por nombre.
// encryption es el valor EFECTIVO (heredado resuelto por zfs list); keystatus
// es available/unavailable/"-" (lote D: cifrado nativo por dataset).
func (c *ZpoolCollector) listDatasets(ctx context.Context) ([]model.Dataset, error) {
	out, err := executil.Run(ctx, 10*time.Second, "zfs", "list", "-Hp",
		"-t", "filesystem,volume",
		"-o", "name,type,compression,used,avail,quota,mountpoint,encryption,keystatus,mounted,origin")
	if err != nil {
		return nil, err
	}
	return parseDatasets(string(out)), nil
}

// parseDatasets - salida de listDatasets, una línea por dataset con las 11
// columnas en ese orden.
func parseDatasets(out string) []model.Dataset {
	datasets := []model.Dataset{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 11 {
			log.Printf("zfs list: línea con %d campos (esperaba 11): %q", len(f), line)
			continue
		}
		origin := f[10]
		if origin == "-" {
			origin = ""
		}
		typ := "fs"
		if f[1] == "volume" {
			typ = "volume"
		}
		datasets = append(datasets, model.Dataset{
			Name:        f[0],
			Type:        typ,
			Compression: f[2],
			UsedBytes:   parseUint(f[3]),
			AvailBytes:  parseUint(f[4]),
			QuotaBytes:  parseUint(f[5]), // '-' → 0 (sin cuota)
			Mountpoint:  f[6],
			Encryption:  f[7],
			KeyStatus:   f[8],
			Mounted:     f[9],
			Origin:      origin,
		})
	}
	return datasets
}

// listSnapshots — 'zfs list -Hp -t snapshot' (creation en epoch con -p).
func (c *ZpoolCollector) listSnapshots(ctx context.Context) ([]model.Snapshot, error) {
	out, err := executil.Run(ctx, 10*time.Second, "zfs", "list", "-Hp",
		"-t", "snapshot", "-o", "name,creation,used")
	if err != nil {
		return nil, err
	}
	snaps := []model.Snapshot{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		_, snapName, _ := strings.Cut(f[0], "@")
		// El mismo predicado que usa la poda: si la UI marcase como "auto" un
		// snapshot que el pruner no toca, la etiqueta mentiría.
		kind := "manual"
		if model.IsAutoSnapName(snapName) {
			kind = "auto"
		}
		snaps = append(snaps, model.Snapshot{
			Name:      snapName,
			Full:      f[0],
			Ts:        time.Unix(int64(parseUint(f[1])), 0).UTC(),
			UsedBytes: parseUint(f[2]),
			Kind:      kind,
		})
	}
	return snaps, nil
}

// --- eventos SSE y series ---

// publishChanges emite pool.status y scrub.progress solo cuando cambian.
func (c *ZpoolCollector) publishChanges(pools []model.Pool) {
	changed := false
	for _, p := range pools {
		if c.prevStatus[p.Name] != "" && c.prevStatus[p.Name] != p.Status {
			c.h.Publish("pool.status", map[string]any{"name": p.Name, "status": p.Status})
			changed = true
		}
		c.prevStatus[p.Name] = p.Status

		pct := int(p.Scrub.Pct)
		if p.Scrub.State == "running" && c.prevPct[p.Name] != pct {
			c.h.Publish("scrub.progress", map[string]any{
				"pool": p.Name, "pct": p.Scrub.Pct, "eta_sec": p.Scrub.EtaSec, "kind": p.Scrub.Kind,
			})
			c.prevPct[p.Name] = pct
		}
		if p.Scrub.State == "done" && (c.prevPct[p.Name] != 100 || !c.prevDoneTs[p.Name].Equal(p.Scrub.Ts)) {
			c.h.Publish("scrub.progress", map[string]any{
				"pool": p.Name, "pct": 100.0, "eta_sec": int64(0), "kind": p.Scrub.Kind,
			})
			c.prevPct[p.Name] = 100
			c.prevDoneTs[p.Name] = p.Scrub.Ts
			changed = true
		}
	}
	if changed {
		c.h.Publish("overview", map[string]any{"reason": "pool.status"})
	}
}

// persistSeries guarda pool.<name>.used_pct cada seriesInterval (con retención).
func (c *ZpoolCollector) persistSeries(ctx context.Context, pools []model.Pool) {
	if c.db == nil {
		return
	}
	now := time.Now()
	for _, p := range pools {
		key := "pool." + p.Name + ".used_pct"
		if last, ok := c.lastSeries[key]; ok && now.Sub(last) < seriesInterval {
			continue
		}
		if p.TotalBytes == 0 {
			continue
		}
		pct := float64(p.UsedBytes) * 100 / float64(p.TotalBytes)
		if _, err := c.db.ExecContext(ctx,
			"INSERT INTO series(source, ts, value) VALUES (?,?,?)",
			key, now.UTC().Format(time.RFC3339), pct); err != nil {
			log.Printf("zpool series: %v", err)
			continue
		}
		c.lastSeries[key] = now
	}
}

// --- helpers de parseo ---

// parseUint convierte un campo numérico de salida -p ('12345' o '-').
func parseUint(s string) uint64 {
	if s == "-" || s == "" {
		return 0
	}
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

// parsePct convierte '12' o '12%' a float64.
func parsePct(s string) float64 {
	s = strings.TrimSuffix(s, "%")
	n, _ := strconv.ParseFloat(s, 64)
	return n
}
