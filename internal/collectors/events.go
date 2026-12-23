// events.go — alertas en tiempo real desde los eventos ZFS: proceso persistente
// 'zpool events -f' (contexto largo, SIN timeout) cuya salida se parsea por
// bloques. Self-contained: no toca la configuración de zed del sistema.
//
// Reconexión con backoff si el proceso muere; si 'zpool events' no está
// disponible (permisos, zfs ausente, dos arranques que mueren al instante) el
// colector se desactiva con un log y el resto del sistema sigue igual (el
// polling de los colectores queda como red de seguridad).
package collectors

import (
	"bufio"
	"context"
	"io"
	"log"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"easyzfs/internal/model"

	"easyzfs/internal/alerts"
	"easyzfs/internal/executil"
)

const (
	eventsMinBackoff = 5 * time.Second
	eventsMaxBackoff = 2 * time.Minute
	// Si el proceso muere antes de este tiempo de vida se considera fallo de
	// arranque: 'zpool events' no está disponible, o todavía no lo está.
	eventsMinAlive = 3 * time.Second
	// Fallos de arranque seguidos tras los que se pasa al ritmo más lento.
	eventsBadStarts = 2
)

// ritmo — la máquina de estados de la reconexión, aparte del bucle y sin
// relojes: decide cuánto se espera hasta el siguiente intento a partir de lo
// que vivió el anterior. Va separada para poder comprobarla sin lanzar
// procesos ni medir tiempos de pared, que es lo que hacía falso un test
// (y además metía una carrera de datos sobre variables globales).
type ritmo struct {
	min, max  time.Duration
	minAlive  time.Duration
	badStarts int
	espera    time.Duration
	avisado   bool
}

// Dos velocidades y nada entre medias: 'min' mientras el fallo pueda ser un
// corte puntual, 'max' en cuanto se repite.

func nuevoRitmo(minB, maxB, minAlive time.Duration) *ritmo {
	return &ritmo{min: minB, max: maxB, minAlive: minAlive, espera: minB}
}

// tras registra un intento que estuvo vivo 'vivio' y devuelve cuánto esperar
// y si toca avisar en el journal (solo la primera vez que se da por no
// disponible, para no repetir la misma línea cada dos minutos).
func (r *ritmo) tras(vivio time.Duration) (time.Duration, bool) {
	if vivio < r.minAlive {
		r.badStarts++
	} else {
		// Ha estado vivo de verdad: lo anterior fue un corte puntual, así que
		// el ritmo vuelve a empezar. Sin esto el backoff solo subía, y un
		// proceso que llevaba meses en pie heredaba la espera de la última
		// reconexión.
		r.badStarts = 0
		r.avisado = false
		r.espera = r.min
		return r.espera, false
	}
	if r.badStarts >= eventsBadStarts {
		// No se abandona: se pasa al ritmo más lento y se sigue intentando.
		r.espera = r.max
		if !r.avisado {
			r.avisado = true
			return r.espera, true
		}
		return r.espera, false
	}
	// Un fallo aislado espera lo mínimo: son solo dos velocidades. Aquí hubo
	// un backoff exponencial (min(2*espera, max)) que no servía de nada,
	// porque con el ritmo reiniciándose en cada arranque sano y el salto al
	// máximo al segundo fallo seguido, nunca podía dar más de un paso. Lo dijo
	// un gate que no cazaba al quitarle la cota: la cota era inalcanzable.
	return r.min, false
}

// kvRe — líneas 'clave = "valor"' o 'clave = 0x…' de los bloques de eventos.
// El valor sin comillas admite varios tokens porque los arrays nvlist se
// imprimen así: 'time = 0x6b2ae8ce 0xbb9f9fa' (segundos y nanosegundos).
// Con un solo \S+ esa línea no casaba y 'time' no llegaba al mapa, que es
// justo el campo que distingue un evento nuevo de la reproducción del búfer.
// El sufijo '(0x…)' tras un valor entrecomillado es el formato con el que
// 'zpool events' traduce vdev_state y vdev_laststate: 'vdev_state =
// "FAULTED" (0x7)'. Sin admitirlo, la línea no casaba y el estado del vdev
// nunca llegaba al mapa.
var kvRe = regexp.MustCompile(`^\s*([a-zA-Z0-9_.]+)\s*=\s*(?:"([^"]*)"(?:\s+\(0x[0-9a-fA-F]+\))?|(\S.*?))\s*$`)

// nvOpenRe / nvCloseRe — delimitadores de un nvlist embebido tal y como los
// imprime zpool_do_events_nvprint: 'clave = (embedded nvlist)' o
// 'clave = (N embedded nvlists)' para un array, y '(end clave)' al cerrar.
// El cierre de un elemento de array sale como '(end clave[0]', sin paréntesis
// final, así que no se exige.
var (
	nvOpenRe  = regexp.MustCompile(`=\s*\((?:\d+ )?embedded nvlists?\)\s*$`)
	nvCloseRe = regexp.MustCompile(`^\s*\(end\s`)
)

// evTimeRe — primer token de 'time', los segundos epoch (UTC) del evento.
var evTimeRe = regexp.MustCompile(`^0x([0-9a-fA-F]+)`)

// eventsMaxBlock — techo del bloque que scanEvents acumula antes de
// entregarlo. Un flujo sin líneas en blanco (p. ej. 'zpool events' sin -v)
// no haría flush nunca y el búfer retendría toda la salida del proceso, que
// con -f no termina: medido, 29 MiB a 500.000 eventos y subiendo.
const eventsMaxBlock = 256 << 10

// parseEventBlock extrae los pares clave=valor de un bloque de evento
// (tolerante: primera aparición de cada clave; cabeceras TIME/fecha no casan).
// Los nvlist embebidos se SALTAN enteros: el 'detector' que abre todo ereport
// repite las claves 'pool' y 'vdev' con el GUID numérico
// (include/sys/fm/protocol.h), y como se imprime antes del payload, su valor
// ganaba y el pool quedaba identificado como '0x91a2b3c4d5e6f708'.
func parseEventBlock(block string) map[string]string {
	out := map[string]string{}
	depth := 0
	for _, line := range strings.Split(block, "\n") {
		if nvOpenRe.MatchString(line) {
			depth++
			continue
		}
		if depth > 0 {
			if nvCloseRe.MatchString(line) {
				depth--
			}
			continue
		}
		m := kvRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := m[1]
		val := m[2]
		if m[3] != "" {
			val = m[3]
		}
		if _, dup := out[key]; !dup {
			out[key] = val
		}
	}
	return out
}

// devShort — 'vdev' del evento a nombre corto de disco para el target de la
// UI: '/dev/sdb1'→'sdb', 'nvme0n1p2'→'nvme0n1', 'ata-XXX-part1'→'ata-XXX'.
func devShort(v string) string {
	v = strings.TrimPrefix(v, "/dev/")
	v = strings.TrimSuffix(v, ".eli")
	if i := strings.LastIndex(v, "-part"); i > 0 && allDigitsStr(v[i+5:]) {
		return v[:i]
	}
	if i := strings.LastIndex(v, "p"); i > 0 && allDigitsStr(v[i+1:]) && !allDigitsStr(v[:i]) {
		return v[:i]
	}
	for _, pre := range []string{"xvd", "sd", "vd", "hd"} {
		if strings.HasPrefix(v, pre) {
			rest := v[len(pre):]
			j := len(rest)
			for j > 0 && rest[j-1] >= '0' && rest[j-1] <= '9' {
				j--
			}
			if j < len(rest) && j > 0 {
				return pre + rest[:j]
			}
			return v
		}
	}
	return v
}

func allDigitsStr(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// EventsCollector — sigue 'zpool events -f' y convierte eventos en alertas.
type EventsCollector struct {
	al *alerts.Alerter
	// since — frontera del histórico: 'zpool events -f' reproduce TODO el
	// búfer de eventos del kernel antes de ponerse a seguir, así que sin
	// esto cada arranque del servicio levantaría una alerta por cada error
	// de E/S y cada cambio de estado que siga en el anillo. Se fija una vez
	// al crear el colector, no en cada reconexión: si 'zpool events' muere y
	// vuelve, lo ocurrido durante la caída sí debe avisarse.
	since int64
	// lastEID — mayor eid visto. El eid es monótono, así que tras una
	// reconexión descarta el tramo del búfer ya procesado sin depender del
	// reloj.
	lastEID uint64
	// lastSec — hora (epoch) más reciente vista en un evento con eid. Es lo
	// que distingue un tramo REPETIDO tras reconectar (horas iguales o
	// anteriores) de un contador REINICIADO por recargar el módulo zfs (eids
	// bajos con horas posteriores). Ver fresh.
	lastSec int64
	// ritmo — nil en producción (se construye con los valores por defecto).
	// Los tests lo fijan ANTES de arrancar la goroutine para poder medir el
	// comportamiento en milisegundos sin tocar nada global.
	ritmo *ritmo
	// sinAlerta — clases desconocidas ya registradas, para avisar de cada una
	// UNA vez y no una por evento (#358). Solo lo toca dispatch, que corre en
	// la goroutine del seguidor.
	sinAlerta map[string]bool
	// logf — nil en producción (log.Printf). Los tests lo cambian para contar
	// líneas sin tocar el logger global.
	logf func(format string, args ...any)
}

// maxClasesSinAlerta — tope del conjunto de clases desconocidas recordadas: el
// conjunto real es pequeño y fijo, el tope es por si un flujo mal formado
// inventa clases.
const maxClasesSinAlerta = 64

// NewEventsCollector crea el colector de eventos ZFS.
func NewEventsCollector(al *alerts.Alerter) *EventsCollector {
	return &EventsCollector{al: al, since: time.Now().Unix()}
}

// fresh decide si un evento merece procesarse: ni parte del histórico previo
// al arranque ni un tramo repetido tras una reconexión. Sin 'time' ni 'eid'
// se procesa (fail-open): perder un aviso real es peor que repetir uno, y el
// deduplicado del Alerter cubre la repetición.
//
// El eid es monótono durante la vida del MÓDULO zfs, no del proceso:
// 'static uint64_t zevent_eid = 0' en module/zfs/fm.c, que vuelve a cero en
// cada carga. La unit no depende de ZFS (para arrancar en hosts sin él) y el
// bucle de Run reconecta siempre (#326), así que tras 'modprobe -r zfs &&
// modprobe zfs' el proceso sigue vivo con el lastEID de la vida anterior. Con
// solo comparar eids, todos los eventos nuevos se descartaban hasta que el
// contador alcanzase al viejo (#356, medido: 0 de 200 aceptados con lastEID en
// 5000), y cada comando zfs genera un history_event, así que eso son miles.
//
// La hora del evento lo distingue: un tramo repetido tras reconectar trae
// horas iguales o anteriores a la más reciente vista; un contador reiniciado
// trae eids bajos con horas POSTERIORES. Límite conocido: si además el reloj
// retrocede durante la recarga, los eventos nuevos parecen repetidos y se
// pierden hasta que la hora supere a la anterior.
func (c *EventsCollector) fresh(ev map[string]string) bool {
	sec, conHora := evSeconds(ev)
	if eid, err := strconv.ParseUint(strings.TrimPrefix(ev["eid"], "0x"), 16, 64); err == nil && eid > 0 {
		// Estrictamente menor: el mismo eid es SIEMPRE el mismo evento repetido.
		reiniciado := eid < c.lastEID && conHora && c.lastSec > 0 && sec > c.lastSec
		if eid <= c.lastEID && !reiniciado {
			return false
		}
		c.lastEID = eid
		if conHora && sec > c.lastSec {
			c.lastSec = sec
		}
	}
	if !conHora {
		return true
	}
	return sec >= c.since
}

// evSeconds — segundos epoch del evento, del primer token de 'time'.
func evSeconds(ev map[string]string) (int64, bool) {
	m := evTimeRe.FindStringSubmatch(ev["time"])
	if m == nil {
		return 0, false
	}
	sec, err := strconv.ParseInt(m[1], 16, 64)
	if err != nil {
		return 0, false
	}
	return sec, true
}

// Name implementa Collector.
func (c *EventsCollector) Name() string { return "events" }

// Run — bucle de reconexión con backoff exponencial. No abandona nunca: tras
// varios arranques fallidos seguidos pasa al ritmo más lento y avisa UNA vez,
// en lugar de salirse del bucle (#326). Salirse convertía un fallo pasajero -el
// servicio arrancando antes de que exista /dev/zfs, una recarga del módulo- en
// la pérdida permanente de las alertas por eventos de ZFS, sin más rastro que
// una línea en el journal y sin nada que volviera a intentarlo.
func (c *EventsCollector) Run(ctx context.Context) {
	r := c.ritmo
	if r == nil {
		r = nuevoRitmo(eventsMinBackoff, eventsMaxBackoff, eventsMinAlive)
	}
	for {
		started := time.Now()
		err := c.follow(ctx)
		if ctx.Err() != nil {
			return
		}
		espera, avisar := r.tras(time.Since(started))
		switch {
		case avisar:
			log.Printf("events: 'zpool events' no responde (%v); se sigue intentando cada %s", err, espera)
		case !r.avisado:
			log.Printf("events: proceso terminado (%v); reconexión en %s", err, espera)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(espera):
		}
	}
}

// eventsArgs — invocación del seguidor de eventos. Va aparte para poder
// fijarla en un test: perder el -v es silencioso, el colector arranca igual y
// no vuelve a avisar de nada.
//
// -v es obligatorio: sin él 'zpool events' imprime una sola línea por evento,
// sin los pares clave=valor y sin la línea en blanco que los separa
// (zpool_main.c, zpool_do_events_next: nvprint y el "\n" final están dentro de
// 'if (opts->verbose)'). Sin esos dos, el parser no recibía nada: ni un solo
// evento llegaba con class, pool ni vdev.
func eventsArgs() []string { return []string{"events", "-v", "-f"} }

// onBlock — tubería completa de un bloque: parsear, descartar lo que ya es
// pasado y despachar. Es un método propio para que un test pueda recorrerla
// entera; el colector llevaba meses sin alertar precisamente porque cada
// pieza se probaba por separado y nunca el conjunto.
func (c *EventsCollector) onBlock(ctx context.Context, block string) {
	ev := parseEventBlock(block)
	if !c.fresh(ev) {
		return
	}
	c.dispatch(ctx, ev)
}

// follow lanza 'zpool events -v -f' y consume bloques hasta que muera el
// proceso o se cancele el contexto.
func (c *EventsCollector) follow(ctx context.Context) error {
	cmd := executil.NewCommand(ctx, "zpool", eventsArgs()...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() {
		if err := scanEvents(stdout, func(block string) { c.onBlock(ctx, block) }); err != nil {
			// El scanner se ha rendido y 'zpool events -f' sigue escribiendo.
			// Llamar a Wait() sin drenar la tubería es un bloqueo PERMANENTE
			// (medido): la tubería se llena, zpool se queda en write(), y Wait
			// espera a un proceso que ya no puede terminar. os/exec lo dice:
			// cierra la tubería DESPUÉS de ver salir al comando.
			//
			// Colgarse aquí deja el seguidor muerto sin una línea en el
			// journal y sin llegar nunca al reintento, que es exactamente el
			// agujero que #326 vino a tapar por la otra puerta.
			log.Printf("events: lectura interrumpida (%v); se reinicia el seguidor", err)
			matarGrupo(cmd)
		}
		done <- cmd.Wait()
	}()
	select {
	case <-ctx.Done():
		matarGrupo(cmd)
		<-done
		return ctx.Err()
	case err := <-done:
		return err
	}
}

// matarGrupo mata el proceso y su grupo. executil.NewCommand pone Setpgid, así
// que matar solo al líder dejaría vivos a los hijos que heredaron la tubería -
// y mientras alguno la tenga abierta, Wait() no vuelve. KillGroup empieza por
// SIGTERM porque un SIGKILL no alcanza al zpool root detrás de sudo (#419).
func matarGrupo(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := executil.KillGroup(cmd.Process.Pid); err != nil {
		_ = cmd.Process.Kill() // sin grupo (o ya muerto): al menos el líder
	}
}

// scanEvents lee bloques separados por líneas en blanco y los entrega a fn.
//
// Devuelve el error del scanner, y ese error IMPORTA: bufio.Scanner se rinde
// para siempre ante una línea mayor que su búfer ("token too long") o ante
// cualquier error de lectura, y entonces vuelve de aquí con el proceso todavía
// vivo y escribiendo. Quien llame tiene que matarlo en lugar de esperarlo
// (#333).
func scanEvents(r io.Reader, fn func(string)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			fn(b.String())
			b.Reset()
		}
	}
	for sc.Scan() {
		line := sc.Text()
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		// Un flujo que no separa los eventos con líneas en blanco acumularía
		// aquí toda la salida del proceso sin entregar nunca nada. Se corta
		// por tamaño: así el bloque se entrega (aunque venga mal formado) y
		// el búfer vuelve a cero en lugar de crecer durante meses.
		if b.Len() >= eventsMaxBlock {
			flush()
		}
	}
	flush()
	return sc.Err()
}

// eventVdev — dispositivo al que se refiere el evento. La clave del payload
// es 'vdev_path' (include/sys/fm/fs/zfs.h). La clave 'vdev' que se leía antes
// solo existe dentro del nvlist 'detector', y allí es el GUID numérico, así
// que el destino de la alerta caía siempre al pool y ninguna alerta llegaba a
// nombrar el disco. 'vdev_physpath' queda como último recurso: lo añade
// zfs_post_state_change cuando el vdev no tiene ruta en /dev.
func eventVdev(ev map[string]string) string {
	for _, k := range []string{"vdev_path", "vdev_physpath"} {
		if v := ev[k]; v != "" {
			return v
		}
	}
	return ""
}

// dispatch mapea un evento ZFS a alerta (o lo ignora: ver sinAlertaLog).
// Source "zed.<class>.<pool>[.<disco>]": distinto del polling ("pool.<name>",
// "scrub.<name>") para que el dedupe no colisione entre vías, y con el sujeto
// dentro para que no colisione entre discos (#365).
func (c *EventsCollector) dispatch(ctx context.Context, ev map[string]string) {
	class := ev["class"]
	if class == "" {
		return
	}
	pool := ev["pool"]
	vdev := eventVdev(ev)
	poolTarget := ""
	if pool != "" {
		poolTarget = "pools:" + pool
	}
	// target: disco si hay vdev, pool si no
	target := poolTarget
	if vdev != "" {
		target = "disks:" + devShort(vdev)
	}
	// Para los textos: nombre corto del disco, el mismo que muestra la UI y
	// que se usa en el target ('/dev/sdc1' → 'sdc'). Si no hay vdev, el pool
	// hace de "dispositivo".
	devLabel := devShort(vdev)
	if devLabel == "" {
		devLabel = pool
	}
	params := map[string]any{"pool": pool, "vdev": devLabel}
	// Fuentes con el sujeto dentro (#365). Con solo "zed.<class>", RaiseKind
	// (que deduplica por source+kind) metía en UNA alerta los eventos de la
	// misma clase de todos los discos y pools: medido, el FAULTED de sdc en
	// 'backup' reescribía la alerta de sdb en 'tank', sin notificar y con el
	// target apuntando aún a sdb. El prefijo zed. se mantiene para no chocar
	// con el polling (pool.<name>, disk.<dev>).
	srcPool := "zed." + class
	if pool != "" {
		srcPool += "." + pool
	}
	srcDisco := srcPool
	if d := devShort(vdev); d != "" {
		srcDisco += "." + d
	}

	switch class {
	case "ereport.fs.zfs.io", "ereport.fs.zfs.checksum", "ereport.fs.zfs.data":
		kind := map[string]string{
			"ereport.fs.zfs.io":       "zfs_io_error",
			"ereport.fs.zfs.checksum": "zfs_checksum_error",
			"ereport.fs.zfs.data":     "zfs_data_error",
		}[class]
		what := "E/S"
		if class == "ereport.fs.zfs.checksum" {
			what = "checksum"
		} else if class == "ereport.fs.zfs.data" {
			what = "datos"
		}
		where := devLabel
		c.al.RaiseKind(ctx, "crit", srcDisco, target,
			"Errores de "+what+" en "+where+" (evento ZFS, pool "+pool+")",
			kind, params)
	case "ereport.fs.zfs.deadman", "ereport.fs.zfs.delay":
		kind := "zfs_io_delay"
		what := "E/S lenta (delay)"
		if class == "ereport.fs.zfs.deadman" {
			kind = "zfs_deadman"
			what = "E/S colgada (deadman)"
		}
		where := devLabel
		c.al.RaiseKind(ctx, "warn", srcDisco, target,
			what+" en "+where+" (evento ZFS, pool "+pool+")",
			kind, params)
	// Inicio/fin de resilver y fin de scrub son sucesos sueltos, no una
	// condición que dure: se despeja la fila antes de levantarla para que
	// cada uno avise aunque el anterior siga sin reconocer (#456). Repetir
	// el MISMO evento lo descarta antes fresh(), por eid.
	case "sysevent.fs.zfs.resilver_start":
		c.al.ClearKind(ctx, srcPool, "resilver_start")
		c.al.RaiseKind(ctx, "info", srcPool, poolTarget,
			"Resilver iniciado en el pool "+pool,
			"resilver_start", params)
	case "sysevent.fs.zfs.resilver_finish":
		c.al.ClearKind(ctx, srcPool, "resilver_finish")
		c.al.RaiseKind(ctx, "info", srcPool, poolTarget,
			"Resilver del pool "+pool+" terminado",
			"resilver_finish", params)
	case "sysevent.fs.zfs.scrub_finish":
		// El evento no trae recuento de errores: dsl_scan.c lo emite con un
		// nvlist auxiliar nulo ('spa_event_notify(spa, NULL, NULL,
		// ESC_ZFS_SCRUB_FINISH)'), así que la clave 'errors' que se leía
		// aquí no existe y la alerta de "scrub con errores" nunca podía
		// dispararse. Quien sí lo sabe es 'zpool status', y de eso se ocupa
		// el polling. Aquí queda el aviso de fin, como en resilver_finish.
		c.al.ClearKind(ctx, srcPool, "scrub_finish")
		c.al.RaiseKind(ctx, "info", srcPool, poolTarget,
			"Scrub del pool "+pool+" terminado",
			"scrub_finish", params)
	case "sysevent.fs.zfs.vdev_statechange":
		state := ev["vdev_state"]
		if state == "" {
			state = ev["state"]
		}
		// Antes solo FAULTED y DEGRADED: un disco arrancado en caliente pasa
		// a REMOVED o UNAVAIL y no generaba ningún aviso.
		if lvl := model.StatusLevel(state); lvl != "" {
			where := devLabel
			c.al.RaiseKind(ctx, lvl, srcDisco, target,
				"El vdev "+where+" pasó a "+state+" (pool "+pool+")",
				"vdev_state", map[string]any{"pool": pool, "vdev": devLabel, "state": state})
		} else if state != "" {
			// De vuelta a ONLINE: fin del incidente. Si el disco vuelve a
			// fallar, es uno nuevo y tiene que avisar (#456).
			c.al.ClearKind(ctx, srcDisco, "vdev_state")
		}
	default:
		c.sinAlertaLog(class, pool)
	}
}

// sinAlertaLog — qué se registra de un evento que no produce alerta (#358).
//
// Las clases sysevent.fs.zfs.* son avisos de ciclo de vida (config_sync,
// trim_*, scrub_start, pool_import...) y entre ellas history_event, que sale
// con CADA comando zfs, incluidos los snapshots de las tareas de la propia
// app: medido en un host real, 512 en dos horas. Registrarlas una a una
// convertía el journal en un eco de 'zfs history'. Se callan.
//
// Cualquier otra clase desconocida (un ereport nuevo de una versión de ZFS
// posterior, por ejemplo) sí interesa, pero basta con saber que existe: se
// registra la primera vez y no más.
func (c *EventsCollector) sinAlertaLog(class, pool string) {
	if strings.HasPrefix(class, "sysevent.fs.zfs.") {
		return
	}
	if c.sinAlerta == nil {
		c.sinAlerta = map[string]bool{}
	}
	if c.sinAlerta[class] || len(c.sinAlerta) >= maxClasesSinAlerta {
		return
	}
	c.sinAlerta[class] = true
	logf := c.logf
	if logf == nil {
		logf = log.Printf
	}
	logf("events: clase %s sin alerta (pool=%s); no se volverá a registrar", class, pool)
}
