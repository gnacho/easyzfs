// runner.go — ejecución de jobs de replicación vía el runner genérico
// internal/longops: pipeline 'zfs send | [ssh] zfs recv' como proceso
// desacoplado; el bookmark/prune posterior se hace aquí al terminar la op.
package replication

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"easyzfs/internal/executil"
	"easyzfs/internal/hub"
	"easyzfs/internal/longops"
	"easyzfs/internal/scheduler"
)

// SnapPrefix — prefijo de los snapshots creados por la replicación.
const SnapPrefix = "ezrepl-"

// BookmarkName — nombre heredado del bookmark, de cuando era uno solo por
// dataset de origen. Ya no se crea con este nombre (ver bookmarkFor), pero se
// sigue ACEPTANDO como base del incremental: los jobs creados antes de #227
// tienen su bookmark con este nombre y, sin el puente, la primera ejecución
// tras actualizar no encontraría base, fallaría el incremental y en un job con
// force_full eso destruye el destino como parte de la actualización.
const BookmarkName = "ezrepl-last"

// bookmarkFor — bookmark de ESTE job. El nombre lleva el id porque dos jobs
// pueden replicar el mismo origen a destinos distintos (el 3-2-1 de toda la
// vida) y un nombre compartido hace que cada uno repunte la base del
// incremental del otro: el delta sale del snapshot del job ajeno y el destino
// propio lo rechaza, porque zfs-receive(8) exige que el snapshot más reciente
// del destino coincida con el origen del stream incremental (#227).
func bookmarkFor(id int64) string {
	return BookmarkName + "-j" + strconv.FormatInt(id, 10)
}

// snapNameFor — snapshot de ESTE job. El timestamp va DELANTE y con ancho
// fijo para que el orden lexicográfico siga siendo el cronológico (prune
// ordena por nombre); el id va detrás para que dos jobs del mismo origen
// vencidos en el mismo tick no pidan el mismo nombre y uno de los dos muera
// con "cannot create snapshot: dataset already exists" (#227).
func snapNameFor(id int64, t time.Time) string {
	return SnapPrefix + t.Format("20060102-150405") + "-j" + strconv.FormatInt(id, 10)
}

// Historial de jobs (scheduler.Store). Interfaz para no acoplar al tipo.
type HistoryRecorder interface {
	RecordHistory(ctx context.Context, jobID int64, tipo, target string, ok bool, detail string) error
}

// Runner — planificador + ejecutor de replication_jobs.
type Runner struct {
	store   *Store
	ops     *longops.Manager
	h       *hub.Hub
	hist    HistoryRecorder
	dataDir string               // dir de datos del daemon (para ssh/)
	alerter scheduler.JobAlerter // aviso de replicación fallida (#472; nil: sin avisos)
	mock    bool                 // MOCK=1: sin zfs/ssh reales (ops simuladas)

	inFlight   map[int64]struct{}
	inFlightMu sync.Mutex
	// keyMu serializa EnsureSSHKey: dos primeras llamadas a la vez generaban
	// dos pares por el mismo .tmp y dejaban la .pub de uno junto a la privada
	// del otro, para siempre (#386).
	keyMu    sync.Mutex
	testGate chan struct{} // solo tests de concurrencia: execute bloquea aquí si != nil

	refresh func(context.Context) // refresca la caché de pools (nil: sin refresco)
}

// refreshTimeout acota la espera del refresco tras una ejecución.
const refreshTimeout = 10 * time.Second

// SetRefresher — función que refresca la caché de pools, datasets y
// snapshots. execute la llama antes de publicar replication.finished y
// job.finished: la UI relee al recibirlos y así ve los snapshots y el
// dataset destino nuevos. Se fija antes de arrancar Run.
func (r *Runner) SetRefresher(f func(context.Context)) { r.refresh = f }

// SetAlerter — activa el aviso job_failed de las replicaciones (#472).
func (r *Runner) SetAlerter(a scheduler.JobAlerter) { r.alerter = a }

// NewRunner crea el runner de replicación.
func NewRunner(st *Store, ops *longops.Manager, h *hub.Hub, hist HistoryRecorder, dataDir string, mock bool) *Runner {
	return &Runner{store: st, ops: ops, h: h, hist: hist, dataDir: dataDir, mock: mock, inFlight: map[int64]struct{}{}}
}

// Store expone el store (handlers HTTP).
func (r *Runner) Store() *Store { return r.store }

// Target — etiqueta legible de la op en longops / historial.
func Target(j *Job) string {
	if j.DestType == "ssh" {
		return fmt.Sprintf("%s → %s@%s:%s", j.Source, j.User, j.Host, j.DestDataset)
	}
	return fmt.Sprintf("%s → %s", j.Source, j.DestDataset)
}

// ErrAlreadyRunning — ya hay una ejecución en curso de ese job (HTTP 409).
var ErrAlreadyRunning = errors.New("ya hay una replicación en curso para este job")

// TryAcquire reserva el slot del job de forma atómica. Si el slot ya está tomado
// devuelve false; si está libre lo toma y devuelve true. Release() lo libera.
// Cierra la ventana TOCTOU entre Running() y ops.Start() (auditoría 7-Ago-2026).
func (r *Runner) TryAcquire(id int64) bool {
	r.inFlightMu.Lock()
	defer r.inFlightMu.Unlock()
	if _, ok := r.inFlight[id]; ok {
		return false
	}
	r.inFlight[id] = struct{}{}
	return true
}

// Release libera el slot del job (se llama en defer desde execute).
func (r *Runner) Release(id int64) {
	r.inFlightMu.Lock()
	delete(r.inFlight, id)
	r.inFlightMu.Unlock()
}

// Running — ¿hay una op de replicación en curso para este job?
// (lectura informativa del registro de longops; la prevención de doble
// ejecución la hace TryAcquire, que es atómica).
func (r *Runner) Running(j *Job) bool {
	t := Target(j)
	for _, op := range r.ops.List() {
		if op.Type == "replication" && op.Target == t && op.Status == longops.StatusRunning {
			return true
		}
	}
	return false
}

// RunNow lanza la ejecución en segundo plano (POST /api/replication/{id}/run).
func (r *Runner) RunNow(ctx context.Context, id int64) error {
	j, err := r.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !r.TryAcquire(j.ID) {
		return ErrAlreadyRunning
	}
	go r.execute(context.Background(), *j)
	return nil
}

// Run — tick cada 30 s: ejecuta los jobs habilitados cuya hora ya pasó
// (misma lógica de NextRun que internal/scheduler).
func (r *Runner) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.check(ctx)
		}
	}
}

// check busca jobs vencidos y los lanza.
func (r *Runner) check(ctx context.Context) {
	jobs, err := r.store.List(ctx)
	if err != nil {
		log.Printf("replication: %v", err)
		return
	}
	now := time.Now()
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		base := j.CreatedAt
		if j.LastRun != nil {
			base = *j.LastRun
		}
		if base.IsZero() {
			base = now
		}
		next, err := scheduler.NextRun(j.Schedule, base)
		if err != nil {
			log.Printf("replication: job %d schedule inválido: %v", j.ID, err)
			continue
		}
		if next.After(now) {
			continue
		}
		if !r.TryAcquire(j.ID) {
			continue
		}
		go r.execute(context.Background(), j)
	}
}

// execute — una ejecución completa: snapshot → pipeline send|recv (longop) →
// bookmark + prune (éxito) o retry completo / error claro (fallo incremental).
func (r *Runner) execute(ctx context.Context, j Job) {
	defer r.Release(j.ID)
	if r.testGate != nil {
		<-r.testGate
	}
	ok := false
	detail := ""
	bookmark := j.LastBookmark
	if err := r.run(ctx, &j); err != nil {
		detail = err.Error()
		log.Printf("replication: job %d (%s): %v", j.ID, Target(&j), err)
	} else {
		ok = true
		detail = "ok"
		bookmark = j.LastBookmark // run() la actualiza al snapshot nuevo
	}
	now := time.Now().UTC()
	if err := r.store.MarkRun(ctx, j.ID, now, ok, errMsg(ok, detail), bookmark); err != nil {
		log.Printf("replication: mark run: %v", err)
	}
	if r.hist != nil {
		if err := r.hist.RecordHistory(ctx, j.ID, "replication", Target(&j), ok, detail); err != nil {
			log.Printf("replication: history: %v", err)
		}
	}
	scheduler.ReportJob(ctx, r.alerter, fmt.Sprintf("repl:%d", j.ID), "replication "+Target(&j), ok, detail)
	// Sin nadie con la UI abierta no hay quien relea: no se espera.
	if r.refresh != nil && !r.mock && r.h.SubscriberCount() > 0 {
		rctx, cancel := context.WithTimeout(ctx, refreshTimeout)
		r.refresh(rctx)
		cancel()
	}
	r.h.Publish("replication.finished", map[string]any{"id": j.ID, "ok": ok, "detail": detail})
	r.h.Publish("job.finished", map[string]any{"id": j.ID, "ok": ok, "detail": detail})
}

func errMsg(ok bool, detail string) string {
	if ok {
		return ""
	}
	return detail
}

// run — cuerpo de la ejecución; actualiza j.LastBookmark al snapshot nuevo en
// caso de éxito.
func (r *Runner) run(ctx context.Context, j *Job) error {
	if err := j.Validate(); err != nil {
		return err
	}
	if r.mock {
		return r.mockRun(ctx, j)
	}
	snap := snapNameFor(j.ID, time.Now())
	fullSnap := j.Source + "@" + snap
	// La base del incremental se resuelve ANTES de crear el snapshot: si 'zfs
	// list' falla no se deja basura ni se arranca un envío con base dudosa.
	base := ""
	if j.LastBookmark != "" {
		b, err := r.incrementalBase(ctx, j)
		if err != nil {
			return err
		}
		base = b
	}
	if _, err := executil.Run(ctx, 60*time.Second, "zfs", "snapshot", fullSnap); err != nil {
		return fmt.Errorf("snapshot %s: %w", fullSnap, err)
	}
	// Si la función vuelve sin pasar por postSuccess (cualquier error o
	// cancelación), el snapshot recién creado no sirve de base para el
	// próximo incremental: se borra aquí para no dejarlo huérfano en cada
	// intento fallido (issue #196 — prune() solo corre en el camino de éxito).
	ok := false
	defer func() {
		if ok {
			return
		}
		if _, err := executil.Run(ctx, 30*time.Second, "zfs", "destroy", fullSnap); err != nil {
			log.Printf("replication: job %d: limpieza de %s tras fallo: %v", j.ID, fullSnap, err)
		}
	}()
	incremental := base != ""
	op, err := r.ops.StartDirect("replication", Target(j), "bash", "-c", r.pipeline(j, fullSnap, base))
	if err != nil {
		return fmt.Errorf("lanzar replicación: %w", err)
	}
	res := r.waitOp(ctx, op.ID)
	if res.Status == longops.StatusDone {
		r.postSuccess(ctx, j, snap)
		ok = true
		return nil
	}
	if res.Status == longops.StatusCanceled {
		return errors.New("cancelada por el usuario")
	}
	if !incremental {
		// El destino ya existe: o es un envío nuestro que se cortó, o una copia
		// nuestra que no llegó a registrarse, o no es nuestro y no se toca.
		if c := causaDeFallo(res, j.DestDataset); c != fallaDestinoExiste && c != fallaParcial {
			return fmt.Errorf("envío completo falló: %s", opError(res))
		}
		base, err = r.resumeFirst(ctx, j)
		if err != nil {
			return err
		}
		op, err = r.ops.StartDirect("replication", Target(j), "bash", "-c", r.pipeline(j, fullSnap, base))
		if err != nil {
			return fmt.Errorf("lanzar replicación: %w", err)
		}
		res = r.waitOp(ctx, op.ID)
		if res.Status != longops.StatusDone {
			return fmt.Errorf("el reintento del primer envío también falló: %s", opError(res))
		}
		r.postSuccess(ctx, j, snap)
		ok = true
		return nil
	}
	// Un corte anterior dejó en el destino una recepción a medias (recv -s) y
	// el incremental nuevo choca con ella. No es divergencia: se descarta lo
	// parcial (zfs receive -A no toca los snapshots ya recibidos) y se
	// reintenta UNA vez (#406, decisión del usuario).
	if causaDeFallo(res, j.DestDataset) == fallaParcial {
		log.Printf("replication: job %d: el destino tiene una recepción a medias; se descarta (zfs receive -A) y se reintenta", j.ID)
		if err := r.abortPartial(ctx, j); err != nil {
			return fmt.Errorf("el destino tiene una recepción a medias y no se pudo descartar (zfs receive -A %s): %w", j.DestDataset, err)
		}
		op, err = r.ops.StartDirect("replication", Target(j), "bash", "-c", r.pipeline(j, fullSnap, base))
		if err != nil {
			return fmt.Errorf("lanzar replicación: %w", err)
		}
		res = r.waitOp(ctx, op.ID)
		if res.Status == longops.StatusDone {
			r.postSuccess(ctx, j, snap)
			ok = true
			return nil
		}
		if res.Status == longops.StatusCanceled {
			return errors.New("cancelada por el usuario")
		}
	}
	// El bookmark puede faltar o haberse quedado atrás (corte entre el envío y
	// el registro) sin que haya divergencia: si el último snapshot del destino
	// sigue en el origen, esa es la base. Y si no se puede mirar el destino, no
	// hay certeza para destruirlo.
	if causaDeFallo(res, j.DestDataset) == fallaDivergencia {
		_, common, err := r.commonBase(ctx, j)
		if err != nil {
			return fmt.Errorf("incremental falló y no se pudo comprobar qué hay en el destino, así que no se ha tocado: %w. Detalle: %s", err, opError(res))
		}
		if common != "" {
			log.Printf("replication: job %d: se reintenta desde %s%s, lo último que tiene el destino", j.ID, j.Source, common)
			op, err = r.ops.StartDirect("replication", Target(j), "bash", "-c", r.pipeline(j, fullSnap, common))
			if err != nil {
				return fmt.Errorf("lanzar replicación: %w", err)
			}
			res = r.waitOp(ctx, op.ID)
			if res.Status == longops.StatusDone {
				r.postSuccess(ctx, j, snap)
				ok = true
				return nil
			}
			if res.Status == longops.StatusCanceled {
				return errors.New("cancelada por el usuario")
			}
		}
	}
	sendErr := opError(res)
	causa := causaDeFallo(res, j.DestDataset)
	// Solo una divergencia real justifica destruir el destino. Disco lleno,
	// SSH cortado o un timeout pasaban por aquí y force_full se llevaba la
	// copia entera por un fallo pasajero (#406).
	if causa != fallaDivergencia && causa != fallaSinDestino {
		return fmt.Errorf("incremental falló (el destino no se ha tocado): %s", sendErr)
	}
	// Divergencia (base ausente o destino modificado) o destino desaparecido.
	// Sin force_full: error claro, sin tocar el destino.
	if !j.ForceFull {
		if causa == fallaSinDestino {
			return fmt.Errorf("el destino %s no existe; "+
				"activa force_full en el job para recrearlo con un envío completo. Detalle: %s", j.DestDataset, sendErr)
		}
		return fmt.Errorf("incremental falló (posible divergencia origen/destino); "+
			"activa force_full en el job para reiniciar con un envío completo destruyendo el destino. Detalle: %s", sendErr)
	}
	// Con force_full: destruir destino (si existe) y reintentar completo UNA
	// vez. Sin destino no hay nada que destruir: 'zfs destroy -r' fallaba y el
	// job se quedaba parado para siempre (#408). Si tampoco está el padre
	// (pool de backup sin importar), recv falla sin crear nada.
	log.Printf("replication: job %d: incremental falló (%s); reintentando completo con force_full", j.ID, sendErr)
	if causa == fallaDivergencia {
		if err := r.destroyDest(ctx, j); err != nil {
			return fmt.Errorf("force_full: no se pudo destruir el destino: %w", err)
		}
	}
	op2, err := r.ops.StartDirect("replication", Target(j), "bash", "-c", r.pipeline(j, fullSnap, ""))
	if err != nil {
		return fmt.Errorf("force_full: lanzar envío completo: %w", err)
	}
	res2 := r.waitOp(ctx, op2.ID)
	if res2.Status != longops.StatusDone {
		return fmt.Errorf("force_full: el envío completo también falló: %s", opError(res2))
	}
	r.postSuccess(ctx, j, snap)
	ok = true
	return nil
}

// postSuccess — tras un send|recv correcto: mover el bookmark ezrepl-last al
// snapshot nuevo y podar snapshots ezrepl-* viejos (conservar los 2 últimos).
// Aquí la copia ya está en el destino: si el bookmark falla no es un fallo del
// envío. Se conserva el snapshot, que sirve igual de base (ver commonBase).
func (r *Runner) postSuccess(ctx context.Context, j *Job, snap string) {
	fullSnap := j.Source + "@" + snap
	bm := j.Source + "#" + bookmarkFor(j.ID)
	// El bookmark anterior DE ESTE JOB apunta a un snapshot distinto: se borra
	// primero (zfs bookmark no sobrescribe). Error ignorado: puede no existir
	// aún. El heredado 'ezrepl-last' no se toca: puede seguir siendo la base
	// de otro job del mismo origen que aún no haya corrido tras actualizar.
	_, _ = executil.Run(ctx, 30*time.Second, "zfs", "destroy", bm)
	if _, err := executil.Run(ctx, 30*time.Second, "zfs", "bookmark", fullSnap, bm); err != nil {
		log.Printf("replication: job %d: bookmark %s: %v; el próximo incremental partirá de %s", j.ID, bm, err, fullSnap)
	}
	j.LastBookmark = snap
	r.prune(ctx, j)
	r.pruneDest(ctx, j)
}

// resumeFirst — un envío completo ha chocado con un destino que ya existe.
// Devuelve la base con la que reintentar (vacía = completo otra vez). Solo
// descarta una recepción a medias si su token dice que salió de este job.
func (r *Runner) resumeFirst(ctx context.Context, j *Job) (string, error) {
	out, err := r.destZFS(ctx, j, 30*time.Second, "get", "-H", "-o", "value", "receive_resume_token", j.DestDataset)
	if err != nil {
		return "", fmt.Errorf("el destino %s ya existe y no se pudo comprobar su estado; no se ha tocado: %w", j.DestDataset, err)
	}
	if token := strings.TrimSpace(string(out)); token != "" && token != "-" {
		if !r.ownToken(ctx, j, token) {
			return "", fmt.Errorf("el destino %s tiene una recepción a medias que no consta como de este job; no se ha tocado. "+
				"Si no la necesitas, descártala en el destino con: zfs receive -A %s", j.DestDataset, j.DestDataset)
		}
		log.Printf("replication: job %d: el primer envío se quedó a medias; se descarta (zfs receive -A) y se repite", j.ID)
		if err := r.abortPartial(ctx, j); err != nil {
			return "", fmt.Errorf("el destino tiene una recepción a medias y no se pudo descartar (zfs receive -A %s): %w", j.DestDataset, err)
		}
		return "", nil
	}
	last, common, err := r.commonBase(ctx, j)
	if err != nil {
		return "", fmt.Errorf("el destino %s ya existe y no se pudo comprobar qué contiene; no se ha tocado: %w", j.DestDataset, err)
	}
	if _, own := destSnapTime(last, j.DestDataset, j.ID); common == "" || !own {
		return "", fmt.Errorf("el destino %s ya existe y no es una copia de este job; no se ha tocado. "+
			"Elige otro destino, o renómbralo o bórralo a mano si no lo necesitas", j.DestDataset)
	}
	return common, nil
}

var (
	reResumeToken = regexp.MustCompile(`^[0-9a-f]+(-[0-9a-f]+)+$`)
	reToname      = regexp.MustCompile(`(?m)^\s*toname = (\S+)\s*$`)
)

// ownToken — ¿la recepción a medias es de un envío de este job? 'zfs send -nvt'
// imprime el contenido del token y después falla si el snapshot ya no existe,
// que es lo normal aquí: cuenta la salida, no el código.
func (r *Runner) ownToken(ctx context.Context, j *Job, token string) bool {
	if !reResumeToken.MatchString(token) {
		return false
	}
	out, _ := executil.RunTolerant(ctx, 30*time.Second, "zfs", "send", "-nvt", token)
	m := reToname.FindSubmatch(out)
	if m == nil {
		return false
	}
	_, own := destSnapTime(string(m[1]), j.Source, j.ID)
	return own
}

// commonBase — último snapshot del destino y, si el origen todavía lo tiene
// (mismo guid), con qué nombre: "@snapshot" o "#bookmark". Es la única base
// que zfs-receive(8) acepta. common vacío = el origen ya no lo tiene.
func (r *Runner) commonBase(ctx context.Context, j *Job) (last, common string, err error) {
	out, err := r.destZFS(ctx, j, 60*time.Second, "list", "-H", "-t", "snapshot", "-o", "name,guid", "-s", "createtxg", j.DestDataset)
	if err != nil {
		return "", "", err
	}
	lastGUID := ""
	for _, l := range strings.Split(string(out), "\n") {
		if name, guid, ok := strings.Cut(strings.TrimSpace(l), "\t"); ok && strings.HasPrefix(name, j.DestDataset+"@") {
			last, lastGUID = name, guid
		}
	}
	if lastGUID == "" {
		return "", "", nil
	}
	// '-d 1' y el dataset en -t: ver sourceBookmarks.
	out, err = executil.Run(ctx, 60*time.Second, "zfs", "list", "-H", "-o", "name,guid",
		"-d", "1", "-t", "filesystem,volume,snapshot,bookmark", j.Source)
	if err != nil {
		return "", "", err
	}
	for _, l := range strings.Split(string(out), "\n") {
		name, guid, ok := strings.Cut(strings.TrimSpace(l), "\t")
		rest := strings.TrimPrefix(name, j.Source)
		if !ok || guid != lastGUID || rest == name || rest == "" {
			continue
		}
		// El nombre va a la línea de bash del envío.
		if (rest[0] == '@' || rest[0] == '#') && reBaseName.MatchString(rest[1:]) {
			common = rest
			if rest[0] == '@' {
				break
			}
		}
	}
	return last, common, nil
}

// reBaseName — nombres que pueden ir sin comillas en el pipeline.
var reBaseName = regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`)

// pruneDest aplica la retención del job a sus snapshots ezrepl-*-j<id> en el
// DESTINO (#474). Sin esto se acumulaban para siempre: un job horario dejaba
// ~8.760 al año y el espacio liberado en el origen nunca se liberaba allí.
// El más reciente se conserva siempre, sea cual sea su edad: es el que tiene
// que coincidir con la base del próximo incremental. Solo toca los snapshots
// con el sufijo de este job; los manuales o de otras herramientas, nunca.
// Fallo no fatal, como prune: se registra y la próxima ejecución reintenta.
func (r *Runner) pruneDest(ctx context.Context, j *Job) {
	keep, err := scheduler.ParseRetention(retentionOrDefault(j.Retention))
	if err != nil {
		log.Printf("replication: job %d: retención %q: %v", j.ID, j.Retention, err)
		return
	}
	out, err := r.destZFS(ctx, j, 60*time.Second, "list", "-H", "-t", "snapshot", "-o", "name", j.DestDataset)
	if err != nil {
		log.Printf("replication: job %d: prune destino list %s: %v", j.ID, j.DestDataset, err)
		return
	}
	type destSnap struct {
		name string
		ts   time.Time
	}
	var snaps []destSnap
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if ts, ok := destSnapTime(l, j.DestDataset, j.ID); ok {
			snaps = append(snaps, destSnap{l, ts})
		}
	}
	sort.Slice(snaps, func(a, b int) bool { return snaps[a].ts.Before(snaps[b].ts) })
	cutoff := time.Now().Add(-keep)
	for _, s := range snaps[:max(0, len(snaps)-1)] {
		if !s.ts.Before(cutoff) {
			break // ordenados: el resto es más reciente
		}
		if _, err := r.destZFS(ctx, j, 60*time.Second, "destroy", s.name); err != nil {
			log.Printf("replication: job %d: prune destino destroy %s: %v", j.ID, s.name, err)
		}
	}
}

// destSnapTime — fecha de un snapshot '<dest>@ezrepl-<AAAAMMDD-HHMMSS>-j<id>'
// de ESTE job (la misma hora local con la que lo nombra snapNameFor).
func destSnapTime(name, dest string, id int64) (time.Time, bool) {
	prefix := dest + "@" + SnapPrefix
	suffix := "-j" + strconv.FormatInt(id, 10)
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, suffix) {
		return time.Time{}, false
	}
	ts := strings.TrimSuffix(strings.TrimPrefix(name, prefix), suffix)
	t, err := time.ParseInLocation("20060102-150405", ts, time.Local)
	return t, err == nil
}

// destZFS ejecuta un comando zfs en el destino: local, o vía SSH con las
// mismas opciones que el envío. Los nombres ya pasaron ValidateDataset, así
// que no llevan nada que la shell remota pueda interpretar.
func (r *Runner) destZFS(ctx context.Context, j *Job, timeout time.Duration, args ...string) ([]byte, error) {
	if j.DestType == "ssh" {
		a := append(r.sshArgs(j), j.User+"@"+j.Host, "zfs")
		return executil.RunDirect(ctx, timeout, "ssh", append(a, args...)...)
	}
	return executil.Run(ctx, timeout, "zfs", args...)
}

// prune conserva solo los 2 snapshots ezrepl-* más recientes de este job en el
// origen. Los de otros jobs vivos no se tocan: pueden ser la base de su próximo
// incremental. Los que no llevan id o son de un job borrado no tienen quien los
// recoja y cuentan como propios.
// Fallo no fatal: se registra y se sigue (la próxima ejecución lo reintenta).
func (r *Runner) prune(ctx context.Context, j *Job) {
	out, err := executil.Run(ctx, 30*time.Second, "zfs", "list", "-H", "-t", "snapshot", "-o", "name", j.Source)
	if err != nil {
		log.Printf("replication: prune list %s: %v", j.Source, err)
		return
	}
	vivos, err := r.liveJobs(ctx)
	if err != nil {
		log.Printf("replication: prune %s: %v", j.Source, err)
		return
	}
	prefix := j.Source + "@" + SnapPrefix
	var snaps []string
	for _, l := range strings.Split(string(out), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, prefix) {
			if _, id, ok := strings.Cut(l[len(prefix):], "-j"); ok && id != strconv.FormatInt(j.ID, 10) && vivos[id] {
				continue
			}
			snaps = append(snaps, l)
		}
	}
	sort.Strings(snaps) // el sufijo timestamp ordena cronológicamente
	for _, s := range snaps[:max(0, len(snaps)-2)] {
		if _, err := executil.Run(ctx, 60*time.Second, "zfs", "destroy", s); err != nil {
			log.Printf("replication: prune destroy %s: %v", s, err)
		}
	}
}

// liveJobs — ids de los jobs que existen ahora.
func (r *Runner) liveJobs(ctx context.Context) (map[string]bool, error) {
	ids := map[string]bool{}
	if r.store == nil {
		return ids, nil
	}
	jobs, err := r.store.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, j := range jobs {
		ids[strconv.FormatInt(j.ID, 10)] = true
	}
	return ids, nil
}

// abortPartial — 'zfs recv -A' del destino (local o vía SSH): descarta una
// recepción interrumpida de 'zfs recv -s'. Solo borra el estado parcial.
func (r *Runner) abortPartial(ctx context.Context, j *Job) error {
	if j.DestType == "ssh" {
		args := append(r.sshArgs(j), j.User+"@"+j.Host, "zfs", "recv", "-A", j.DestDataset)
		_, err := executil.RunDirect(ctx, 60*time.Second, "ssh", args...)
		return err
	}
	_, err := executil.Run(ctx, 60*time.Second, "zfs", "recv", "-A", j.DestDataset)
	return err
}

// causaFallo — por qué falló un incremental, según lo que imprime libzfs.
type causaFallo int

const (
	fallaOtra          causaFallo = iota // red, espacio, timeout...: no se toca el destino
	fallaDivergencia                     // la base no existe o el destino cambió: force_full
	fallaParcial                         // recepción a medias en el destino: recv -A y reintento
	fallaSinDestino                      // el destino no existe: force_full = envío completo sin destroy (#408)
	fallaDestinoExiste                   // envío completo sobre un destino que ya existe
)

// reFuenteIncr — "incremental source (%s) does not exist" e "incremental
// source %#llx no longer exists" (lib/libzfs/libzfs_sendrecv.c).
var reFuenteIncr = regexp.MustCompile(`incremental source \S+ (does not exist|no longer exists)`)

// causaDeFallo mira TODA la salida de la op, no solo la última línea: libzfs
// parte sus mensajes en dos líneas ("does not\nmatch incremental source") y el
// "broken pipe" del emisor puede llegar después del error del receptor.
// dest es el destino del job: solo su ausencia cuenta, no la de otro dataset
// que aparezca en el texto.
func causaDeFallo(op longops.Op, dest string) causaFallo {
	txt := strings.Join(strings.Fields(strings.Join(op.Lines, " ")+" "+op.Error), " ")
	switch {
	case strings.Contains(txt, "destination '"+dest+"' does not exist"):
		return fallaSinDestino
	case strings.Contains(txt, "destination '"+dest+"' exists"):
		return fallaDestinoExiste
	case strings.Contains(txt, "partially-complete state"):
		return fallaParcial
	case strings.Contains(txt, "does not match incremental source"),
		strings.Contains(txt, "has been modified since most recent snapshot"),
		reFuenteIncr.MatchString(txt):
		return fallaDivergencia
	}
	return fallaOtra
}

// destroyDest — 'zfs destroy -r' del destino (local o vía SSH) para force_full.
func (r *Runner) destroyDest(ctx context.Context, j *Job) error {
	if j.DestType == "ssh" {
		args := append(r.sshArgs(j), j.User+"@"+j.Host, "zfs", "destroy", "-r", j.DestDataset)
		_, err := executil.RunDirect(ctx, 120*time.Second, "ssh", args...)
		return err
	}
	_, err := executil.Run(ctx, 120*time.Second, "zfs", "destroy", "-r", j.DestDataset)
	return err
}

// sourceBookmarks — bookmarks existentes del dataset de origen.
// Se piden junto al propio dataset ('-t filesystem,volume,bookmark') porque
// 'bookmark' vale como filtro -t pero NO como operando de 'zfs list': así la
// línea del propio dataset garantiza salida y se puede distinguir "este origen
// no tiene bookmarks" (exit 0, solo su línea) de "zfs ha fallado" (error),
// que es justo lo que no se puede confundir antes de un envío incremental.
// El '-d 1' es imprescindible (#539): zfs_do_list solo baja por su cuenta a
// los hijos del operando cuando -t es EXACTAMENTE 'snapshot' o 'bookmark';
// con tipos mezclados y sin -r/-d devuelve solo el dataset, así que no se
// veía ningún bookmark y el heredado 'ezrepl-last' nunca servía de puente.
// Las líneas de hijos filesystem/volume que trae -d 1 no llevan '#' y se
// descartan abajo.
func (r *Runner) sourceBookmarks(ctx context.Context, src string) (map[string]bool, error) {
	out, err := executil.Run(ctx, 30*time.Second, "zfs", "list", "-H", "-o", "name",
		"-d", "1", "-t", "filesystem,volume,bookmark", src)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, l := range strings.Split(string(out), "\n") {
		if _, name, ok := strings.Cut(strings.TrimSpace(l), "#"); ok {
			names[name] = true
		}
	}
	return names, nil
}

// incrementalBase — nombre del bookmark que sirve de base al incremental: el
// del job y, mientras no exista, el heredado de antes de #227.
// Si no hay ninguno de los dos se devuelve el del job y se deja fallar al
// envío: ese es el camino normal de divergencia, el que force_full recupera.
// Un error de 'zfs list' NO se interpreta como ausencia: se propaga y el job
// falla sin tocar nada, porque confundirlos acaba en 'zfs destroy -r' del
// destino en los jobs con force_full.
func (r *Runner) incrementalBase(ctx context.Context, j *Job) (string, error) {
	own := bookmarkFor(j.ID)
	names, err := r.sourceBookmarks(ctx, j.Source)
	if err != nil {
		return "", fmt.Errorf("listar bookmarks de %s: %w", j.Source, err)
	}
	if names[own] {
		return own, nil
	}
	if names[BookmarkName] {
		log.Printf("replication: job %d: base incremental en el bookmark heredado %s#%s; tras esta ejecución pasa a %s",
			j.ID, j.Source, BookmarkName, own)
		return BookmarkName, nil
	}
	return own, nil
}

// pipeline — 'set -o pipefail; zfs send -v … | [ssh …] zfs recv -s <dest>'.
// base vacío = envío completo; sin '@' ni '#' delante es un bookmark. Todos los interpolados pasaron por las
// whitelists de Validate(), y el nombre del bookmark lo genera el programa.
func (r *Runner) pipeline(j *Job, fullSnap, base string) string {
	// El privilegio va en cada comando, NO en el bash que los une: el shell se
	// lanza con StartDirect porque `sudo bash -c …` es root sin restricción
	// posible (y, de hecho, ningún sudoers de EasyZFS autoriza bash, así que
	// elevarlo solo conseguía que sudo denegase la transferencia entera).
	zfs := executil.ShellPrefix("zfs") + "zfs"
	send := zfs + " send -v"
	if j.Raw {
		send += " -w"
	}
	if base != "" {
		if base[0] != '@' && base[0] != '#' {
			base = "#" + base
		}
		send += " -i " + j.Source + base
	}
	send += " " + fullSnap
	recv := zfs + " recv -s " + j.DestDataset
	if j.DestType == "ssh" {
		// El 'zfs recv' remoto lo ejecuta el usuario del destino en SU host:
		// la política de privilegios local no pinta nada ahí. Y el ssh local
		// tampoco se eleva (la clave vive en <datadir>/ssh, del usuario del
		// servicio).
		recv = "ssh " + strings.Join(r.sshArgs(j), " ") + " " +
			j.User + "@" + j.Host + " 'zfs recv -s " + j.DestDataset + "'"
	}
	return "set -o pipefail; " + send + " | " + recv
}

// waitOp espera a que la op termine (sondeo ligero; longops no tiene wait).
func (r *Runner) waitOp(ctx context.Context, id string) longops.Op {
	for {
		select {
		case <-ctx.Done():
			_ = r.ops.Cancel(id)
		case <-time.After(300 * time.Millisecond):
		}
		op, err := r.ops.Get(id)
		if err == nil && op.Status != longops.StatusRunning {
			return op
		}
	}
}

// opError — mensaje legible de una op fallida: exit status + última línea.
func opError(op longops.Op) string {
	msg := op.Error
	if n := len(op.Lines); n > 0 {
		last := strings.TrimSpace(op.Lines[n-1])
		if last != "" {
			msg = last + " (" + op.Error + ")"
		}
	}
	return msg
}

// mockRun — MOCK=1: sin zfs/ssh reales. Local: progreso y éxito; SSH: fallo
// de autenticación legible (permite capturas y smoke del camino de error).
func (r *Runner) mockRun(ctx context.Context, j *Job) error {
	snap := snapNameFor(j.ID, time.Now())
	var script string
	fail := false
	if j.DestType == "ssh" {
		fail = true
		script = fmt.Sprintf("echo '%s@%s: Permission denied (publickey).' ; sleep 2; exit 1", j.User, j.Host)
	} else {
		script = "echo 'send: 412 MiB / 1,2 GiB (34 %)…'; sleep 2; echo 'send: 1,2 GiB / 1,2 GiB (100 %)…'; sleep 1"
	}
	op, err := r.ops.StartDirect("replication", Target(j), "bash", "-c", script)
	if err != nil {
		return err
	}
	res := r.waitOp(ctx, op.ID)
	if fail {
		return fmt.Errorf("ssh: Permission denied (publickey) — instala la clave pública del servidor en el destino (GET /api/replication/sshkey)")
	}
	if res.Status != longops.StatusDone {
		return fmt.Errorf("%s", opError(res))
	}
	j.LastBookmark = snap
	return nil
}
