// Package scheduler — jobs programados (snapshot/scrub/trim/smart_short/smart_long):
// cálculo de next_run, ejecución y historial en tabla.
package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"easyzfs/internal/actions"
	"easyzfs/internal/hub"
	"easyzfs/internal/model"
)

// Job — contrato GET /api/jobs (next_run se calcula en el handler).
type Job struct {
	ID         int64      `json:"id"`
	Tipo       string     `json:"tipo"` // "snapshot" | "scrub" | "trim" | "smart_short" | "smart_long"
	Target     string     `json:"target"`
	Schedule   string     `json:"schedule"`
	Retention  string     `json:"retention"`
	Enabled    bool       `json:"enabled"`
	LastRun    *time.Time `json:"last_run"`
	LastResult string     `json:"last_result"`
	NextRun    *time.Time `json:"next_run,omitempty"`
	CreatedAt  time.Time  `json:"-"` // base de planificación si nunca se ejecutó
}

// HistoryEntry — contrato GET /api/jobs/history.
type HistoryEntry struct {
	Ts     time.Time `json:"ts"`
	Tipo   string    `json:"tipo"`
	Target string    `json:"target"`
	OK     bool      `json:"ok"`
	Detail string    `json:"detail"`
}

// ValidTipos — tipos de job admitidos.
var ValidTipos = map[string]bool{
	"snapshot": true, "scrub": true, "trim": true, "smart_short": true, "smart_long": true,
}

// ValidRetentions — retenciones que ofrece el desplegable de tareas. Está
// aquí para que un test pueda cruzar las dos orillas: lo que el front puede
// mandar contra lo que ParseRetention acepta. Es justo la comprobación que
// faltaba cuando '1w' estuvo en la UI sin estar en el parser (#225).
var ValidRetentions = []string{"1w", "1m", "3m", "1y"}

// ErrNotFound — job inexistente.
var ErrNotFound = errors.New("job no encontrado")

// ErrAlreadyRunning — ya hay una ejecución en curso de ese job (HTTP 409).
var ErrAlreadyRunning = errors.New("ya hay una ejecución en curso de esta tarea")

// Store — persistencia de jobs e historial.
type Store struct {
	db *sql.DB
}

// NewStore crea el store de jobs.
func NewStore(d *sql.DB) *Store {
	return &Store{db: d}
}

// List devuelve todos los jobs.
func (st *Store) List(ctx context.Context) ([]Job, error) {
	rows, err := st.db.QueryContext(ctx,
		"SELECT id, tipo, target, schedule, COALESCE(retention,''), enabled, last_run, COALESCE(last_result,''), created_at FROM jobs ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var en int
		var last sql.NullString
		var created string
		if err := rows.Scan(&j.ID, &j.Tipo, &j.Target, &j.Schedule, &j.Retention, &en, &last, &j.LastResult, &created); err != nil {
			return nil, err
		}
		j.Enabled = en != 0
		if last.Valid && last.String != "" {
			t := parseTS(last.String)
			j.LastRun = &t
		}
		j.CreatedAt = parseTS(created)
		out = append(out, j)
	}
	return out, rows.Err()
}

// Get devuelve un job por id.
func (st *Store) Get(ctx context.Context, id int64) (*Job, error) {
	jobs, err := st.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range jobs {
		if jobs[i].ID == id {
			return &jobs[i], nil
		}
	}
	return nil, ErrNotFound
}

// Create inserta un job y devuelve su id.
func (st *Store) Create(ctx context.Context, j *Job) (int64, error) {
	res, err := st.db.ExecContext(ctx,
		"INSERT INTO jobs(tipo, target, schedule, retention, enabled) VALUES (?,?,?,?,1)",
		j.Tipo, j.Target, j.Schedule, j.Retention)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// Update aplica cambios parciales (enabled/schedule/retention).
func (st *Store) Update(ctx context.Context, id int64, enabled *bool, schedule, retention *string) error {
	if enabled != nil {
		en := 0
		if *enabled {
			en = 1
		}
		if _, err := st.db.ExecContext(ctx, "UPDATE jobs SET enabled=? WHERE id=?", en, id); err != nil {
			return err
		}
	}
	if schedule != nil {
		if _, err := ParseSchedule(*schedule); err != nil {
			return err
		}
		if _, err := st.db.ExecContext(ctx, "UPDATE jobs SET schedule=? WHERE id=?", *schedule, id); err != nil {
			return err
		}
	}
	if retention != nil {
		if _, err := st.db.ExecContext(ctx, "UPDATE jobs SET retention=? WHERE id=?", *retention, id); err != nil {
			return err
		}
	}
	return nil
}

// Delete elimina un job.
func (st *Store) Delete(ctx context.Context, id int64) error {
	res, err := st.db.ExecContext(ctx, "DELETE FROM jobs WHERE id=?", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// MarkRun registra el resultado de la última ejecución.
func (st *Store) MarkRun(ctx context.Context, id int64, ts time.Time, result string) error {
	_, err := st.db.ExecContext(ctx,
		"UPDATE jobs SET last_run=?, last_result=? WHERE id=?",
		ts.UTC().Format(time.RFC3339), result, id)
	return err
}

// RecordHistory añade una entrada al historial.
func (st *Store) RecordHistory(ctx context.Context, jobID int64, tipo, target string, ok bool, detail string) error {
	okInt := 0
	if ok {
		okInt = 1
	}
	_, err := st.db.ExecContext(ctx,
		"INSERT INTO job_history(ts, job_id, tipo, target, ok, detail) VALUES (?,?,?,?,?,?)",
		time.Now().UTC().Format(time.RFC3339), jobID, tipo, target, okInt, detail)
	return err
}

// History devuelve las últimas entradas del historial.
func (st *Store) History(ctx context.Context, limit int) ([]HistoryEntry, error) {
	rows, err := st.db.QueryContext(ctx,
		"SELECT ts, tipo, target, ok, COALESCE(detail,'') FROM job_history ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	for rows.Next() {
		var e HistoryEntry
		var ts string
		var ok int
		if err := rows.Scan(&ts, &e.Tipo, &e.Target, &ok, &e.Detail); err != nil {
			return nil, err
		}
		e.Ts = parseTS(ts)
		e.OK = ok != 0
		out = append(out, e)
	}
	return out, rows.Err()
}

// Scheduler ejecuta los jobs cuando toca.
type Scheduler struct {
	store   *Store
	actions *actions.Service
	h       *hub.Hub
	disks   func() []model.Disk   // caché de discos para smart_* con target 'all'
	refresh func(context.Context) // refresca la caché de pools (nil: sin refresco)
	alerter JobAlerter            // aviso de job fallido (nil: sin avisos)

	// inFlight — jobs en ejecución ahora mismo. Sin esto el mismo job corría
	// dos veces a la vez (#349): un doble clic en "Ejecutar ahora", o el tick
	// llegando mientras corre uno lanzado a mano, porque last_run solo se
	// escribe al TERMINAR y durante la ejecución el job sigue pareciendo
	// vencido. replication.Runner ya lo resolvía así; aquí faltaba.
	inFlightMu sync.Mutex
	inFlight   map[int64]struct{}
}

// claim reserva el job de forma atómica: false si ya está en curso.
func (s *Scheduler) claim(id int64) bool {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlight == nil {
		s.inFlight = map[int64]struct{}{}
	}
	if _, ok := s.inFlight[id]; ok {
		return false
	}
	s.inFlight[id] = struct{}{}
	return true
}

func (s *Scheduler) release(id int64) {
	s.inFlightMu.Lock()
	delete(s.inFlight, id)
	s.inFlightMu.Unlock()
}

// refreshTimeout acota la espera del refresco tras un job.
const refreshTimeout = 10 * time.Second

// SetRefresher — función que refresca la caché de pools, datasets y
// snapshots. runJob la llama antes de publicar job.finished: la UI relee las
// listas al recibir el evento y así ya ve los snapshots que creó o purgó el
// job. Se fija antes de arrancar Run.
func (s *Scheduler) SetRefresher(f func(context.Context)) { s.refresh = f }

// JobAlerter — lo que necesitan scheduler y replicación del alerter para
// avisar de un job fallido (#472). Interfaz para no importar alerts aquí.
type JobAlerter interface {
	RaiseKind(ctx context.Context, level, source, target, message, kind string, params map[string]any)
	ClearKind(ctx context.Context, source, kind string)
}

// SetAlerter — activa el aviso job_failed.
func (s *Scheduler) SetAlerter(a JobAlerter) { s.alerter = a }

// JobFailedKind — kind de la alerta de job fallido (tipo de preferencia propio).
const JobFailedKind = "job_failed"

// maxErrAlert — el error de zfs/ssh puede ser largo; en la alerta basta el
// principio (el detalle completo queda en el historial de la tarea).
const maxErrAlert = 300

// ReportJob — avisa de un job fallido o despeja su aviso si ha ido bien
// (#472). Hasta ahora un fallo solo quedaba en last_result y el historial:
// un snapshot o una replicación podía dejar de funcionar para siempre (p. ej.
// tras renombrar el dataset) sin que nadie se enterase. source identifica el
// job ("job:<id>", "repl:<id>": las dos tablas tienen ids propios).
func ReportJob(ctx context.Context, a JobAlerter, source, task string, ok bool, detail string) {
	if a == nil {
		return
	}
	if ok {
		a.ClearKind(ctx, source, JobFailedKind)
		return
	}
	if r := []rune(detail); len(r) > maxErrAlert {
		detail = string(r[:maxErrAlert]) + "…"
	}
	a.RaiseKind(ctx, "warn", source, "tasks",
		fmt.Sprintf("La tarea %s ha fallado: %s", task, detail),
		JobFailedKind, map[string]any{"task": task, "error": detail})
}

// New crea el scheduler.
func New(st *Store, act *actions.Service, h *hub.Hub, disks func() []model.Disk) *Scheduler {
	return &Scheduler{store: st, actions: act, h: h, disks: disks}
}

// Run — tick cada 30 s: ejecuta los jobs habilitados cuya hora ya pasó.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.check(ctx)
		}
	}
}

// check busca jobs vencidos y los lanza.
func (s *Scheduler) check(ctx context.Context) {
	jobs, err := s.store.List(ctx)
	if err != nil {
		log.Printf("scheduler: %v", err)
		return
	}
	now := time.Now()
	for _, j := range jobs {
		if !j.Enabled {
			continue
		}
		// Base: última ejecución, o creación si nunca se ejecutó.
		base := j.CreatedAt
		if j.LastRun != nil {
			base = *j.LastRun
		}
		if base.IsZero() {
			base = now
		}
		next, err := NextRun(j.Schedule, base)
		if err != nil {
			log.Printf("scheduler: job %d schedule inválido: %v", j.ID, err)
			continue
		}
		if next.After(now) {
			continue // aún no toca
		}
		// En curso (lanzado a mano): no es un error, es que el tick ha llegado
		// mientras corre. Cuando termine, MarkRun mueve last_run y el siguiente
		// tick ya calcula la próxima a partir de ahí.
		if !s.claim(j.ID) {
			continue
		}
		s.runJob(ctx, j)
		s.release(j.ID)
	}
}

// RunNow ejecuta un job bajo demanda (POST /api/jobs/{id}/run) en segundo plano.
func (s *Scheduler) RunNow(ctx context.Context, id int64) error {
	j, err := s.store.Get(ctx, id)
	if err != nil {
		return err
	}
	if !s.claim(j.ID) {
		return ErrAlreadyRunning
	}
	go func() {
		defer s.release(j.ID)
		s.runJob(context.Background(), *j)
	}()
	return nil
}

// runJob ejecuta el job según su tipo y registra resultado + historial + SSE.
func (s *Scheduler) runJob(ctx context.Context, j Job) {
	ok := true
	detail := "ok"
	result := "ok"
	// skipped: la operación ya estaba en curso (scrub, resilver, TRIM, test
	// SMART). No es un fallo ni un éxito: no levanta ni despeja job_failed (#476).
	skipped := false
	if err := s.execute(ctx, j); err != nil {
		log.Printf("scheduler: job %d (%s %s): %v", j.ID, j.Tipo, j.Target, err)
		if errors.Is(err, actions.ErrBusy) {
			skipped = true
			detail = "omitido: " + err.Error()
			result = detail
		} else {
			ok = false
			detail = err.Error()
			result = "error: " + detail
		}
	}
	now := time.Now().UTC()
	if err := s.store.MarkRun(ctx, j.ID, now, result); err != nil {
		log.Printf("scheduler: mark run: %v", err)
	}
	if err := s.store.RecordHistory(ctx, j.ID, j.Tipo, j.Target, ok, detail); err != nil {
		log.Printf("scheduler: history: %v", err)
	}
	if !skipped {
		ReportJob(ctx, s.alerter, fmt.Sprintf("job:%d", j.ID), j.Tipo+" "+j.Target, ok, detail)
	}
	// Los SMART no cambian nada de la caché de pools; sin nadie con la UI
	// abierta no hay quien relea, y el job no espera.
	if s.refresh != nil && s.h.SubscriberCount() > 0 &&
		(j.Tipo == "snapshot" || j.Tipo == "scrub" || j.Tipo == "trim") {
		rctx, cancel := context.WithTimeout(ctx, refreshTimeout)
		s.refresh(rctx)
		cancel()
	}
	s.h.Publish("job.finished", map[string]any{"id": j.ID, "ok": ok, "detail": detail})
}

// execute — la acción concreta de cada tipo de job.
func (s *Scheduler) execute(ctx context.Context, j Job) error {
	switch j.Tipo {
	case "snapshot":
		// Con el id del job (#395): dos jobs en el mismo minuto ya no chocan, y
		// cada uno poda solo lo suyo.
		name := model.AutoSnapName(time.Now(), j.ID)
		if err := s.actions.SnapshotCreate(ctx, "scheduler", j.Target, name, true); err != nil {
			return err
		}
		if j.Retention != "" {
			dur, err := ParseRetention(j.Retention)
			if err != nil {
				return err
			}
			n, err := s.actions.SnapshotPrune(ctx, "scheduler", j.Target, j.ID, j.CreatedAt, time.Now().Add(-dur))
			if err != nil {
				return fmt.Errorf("prune: %w", err)
			}
			if n > 0 {
				log.Printf("scheduler: %d snapshots viejos purgados de %s", n, j.Target)
			}
		}
		return nil
	case "scrub":
		return s.actions.Scrub(ctx, "scheduler", j.Target, "start")
	case "trim":
		return s.actions.Trim(ctx, "scheduler", j.Target)
	case "smart_short", "smart_long":
		testType := "short"
		if j.Tipo == "smart_long" {
			testType = "long"
		}
		if j.Target == "all" {
			if s.disks == nil {
				return fmt.Errorf("sin caché de discos disponible")
			}
			// Un disco con un test ya en marcha no debe tapar el fallo
			// real de otro: el error ErrBusy solo se devuelve si no hay otro.
			var firstErr, firstBusy error
			for _, d := range s.disks() {
				if d.Smart == "unknown" {
					continue
				}
				err := s.actions.SmartTest(ctx, "scheduler", d.Dev, testType)
				switch {
				case err == nil:
				case errors.Is(err, actions.ErrBusy):
					if firstBusy == nil {
						firstBusy = err
					}
				case firstErr == nil:
					firstErr = err
				}
			}
			if firstErr != nil {
				return firstErr
			}
			return firstBusy
		}
		return s.actions.SmartTest(ctx, "scheduler", j.Target, testType)
	}
	return fmt.Errorf("tipo de job desconocido %q", j.Tipo)
}

// parseTS tolera RFC3339 y formato SQLite.
func parseTS(s string) time.Time {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
