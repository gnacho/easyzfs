// UpdateWizard — asistente de actualización multi-paso con barra de progreso
// (UX del actualizador de NetPulse). Autosuficiente: consulta el estado y el
// plan al abrir, y lo abre tanto el ribbon como la fila de Ajustes. Fases:
// confirmación → pasos (download → install → restart) → reinicio → recarga.
// Estado en vivo por SSE (/api/update/stream) con fallback a polling, y
// recarga solo cuando responde un proceso distinto (uptime_sec menor).
import { useCallback, useEffect, useRef, useState } from 'react';
import { ModalBox } from './Modal';
import { useApp } from '../ui/store';
import { getProvider } from '../data';
import { basePath } from '../data/base';
import { IconCheck, IconDownload, IconRefresh } from './icons';
import type { UpdateStatus, UpdateStep } from '../data/types';

interface PlanCheck {
  id: string;
  status: string; // "pass" | "warn" | "fail"
  title: string;
  summary: string;
}

interface UpdateWizardProps {
  onClose: () => void;
}

/** Pasos visibles del asistente (etapas reales que reporta el backend). */
const STEP_ORDER = ['downloading', 'installing', 'restarting'] as const satisfies readonly UpdateStep[];

type Phase = 'confirm' | 'progress' | 'restarting' | 'error';

// Notas de release en bruto (markdown-lite de git) -> líneas limpias:
// se quitan vacíos y trailers Co-authored-by/Signed-off-by.
function cleanNoteLines(notes: string): string[] {
  return notes
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l.length > 0 && !/^(co-authored-by|signed-off-by):/i.test(l));
}

export function UpdateWizard({ onClose }: UpdateWizardProps) {
  const { t } = useApp();
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  const [plan, setPlan] = useState<{ canApply: boolean; checks: PlanCheck[] } | null>(null);
  const [loading, setLoading] = useState(true);
  const [phase, setPhase] = useState<Phase>('confirm');
  const [step, setStep] = useState<UpdateStep>('downloading');
  const [pct, setPct] = useState(0);
  const [errorCode, setErrorCode] = useState<string | null>(null);
  const [ackDown, setAckDown] = useState(false);

  const esRef = useRef<EventSource | null>(null);
  const pollRef = useRef<number | null>(null);
  const uptimeRef = useRef<number>(Number.MAX_SAFE_INTEGER);
  const phaseRef = useRef<Phase>('confirm');
  const seenRef = useRef(false); // ¿hemos visto un apply en curso? (evita el falso final del evento inicial)
  // Update ya en curso al abrir: se adopta en un efecto posterior, cuando
  // startStream ya existe (#451).
  const [adopt, setAdopt] = useState(false);

  const setPhaseBoth = (p: Phase) => {
    phaseRef.current = p;
    setPhase(p);
  };

  // Estado + plan al abrir (autosuficiente: sirve para ribbon y Ajustes).
  useEffect(() => {
    let alive = true;
    Promise.all([getProvider().getUpdateStatus(), getProvider().getUpdatePlan()])
      .then(([st, pl]) => {
        if (!alive) return;
        setStatus(st);
        setPlan(pl);
        // Ya hay un update en curso: adoptarlo en fase de progreso.
        if (st.inProgress) { setPhaseBoth('progress'); setAdopt(true); }
      })
      .catch(() => { /* sin sesión/red: se muestra el error en confirm */ })
      .finally(() => { if (alive) setLoading(false); });
    return () => { alive = false; };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const closeStream = useCallback(() => {
    if (esRef.current) { esRef.current.close(); esRef.current = null; }
    if (pollRef.current !== null) { window.clearInterval(pollRef.current); pollRef.current = null; }
  }, []);

  useEffect(() => closeStream, [closeStream]);

  // Recarga cuando responde un proceso distinto (uptime_sec menor), sea la
  // versión nueva o la anterior repuesta por el failback de apply.sh (#434).
  // Tope de 240 s: por encima de los 180 s que apply.sh espera a la versión
  // nueva antes de volver atrás, para no recargar contra un servidor caído.
  const waitAndReload = useCallback(() => {
    if (phaseRef.current === 'restarting') return;
    setPhaseBoth('restarting');
    const deadline = Date.now() + 240_000;
    const id = window.setInterval(async () => {
      try {
        const v = await getProvider().getVersion();
        if (v.uptime_sec < uptimeRef.current || Date.now() > deadline) {
          window.clearInterval(id);
          window.location.reload();
        }
      } catch {
        /* reiniciando… */
      }
    }, 1500);
  }, []);

  // Reacción central al estado que llega por SSE o polling.
  const handleStatus = useCallback(
    (st: UpdateStatus) => {
      if (st.progress) { setStep(st.progress.step); setPct(st.progress.percentage); }
      if (st.inProgress) {
        seenRef.current = true;
        if (phaseRef.current === 'confirm') setPhaseBoth('progress');
      } else if (phaseRef.current === 'progress' && seenRef.current) {
        // El apply terminó: o reinició (el .path) o falló. El stream muere con
        // el proceso durante el reinicio; si no, cerramos y recargamos.
        closeStream();
        waitAndReload();
      }
    },
    [closeStream, waitAndReload],
  );

  // Fallback a polling si el SSE no está disponible (proxy, etc.).
  const startPolling = useCallback(() => {
    if (pollRef.current !== null) return;
    let fails = 0;
    const poll = async () => {
      try {
        const st = await getProvider().getUpdateStatus();
        if (phaseRef.current !== 'progress' && phaseRef.current !== 'restarting') return;
        handleStatus(st);
      } catch {
        fails += 1;
        // Sin conexión durante el update: casi seguro reiniciando.
        if (fails >= 2 && phaseRef.current === 'progress') { waitAndReload(); }
      }
    };
    void poll();
    pollRef.current = window.setInterval(poll, 2000);
  }, [handleStatus, waitAndReload]);

  const startStream = useCallback(() => {
    try {
      const es = new EventSource(basePath() + 'api/update/stream');
      esRef.current = es;
      es.addEventListener('update', (ev) => {
        try {
          handleStatus(JSON.parse((ev as MessageEvent).data) as UpdateStatus);
        } catch { /* payload corrupto: espera el próximo */ }
      });
      es.onerror = () => {
        // El stream MUERE con el proceso durante el reinicio final.
        if (phaseRef.current === 'restarting') return;
        if (step === 'restarting') {
          closeStream();
          waitAndReload();
          return;
        }
        closeStream();
        startPolling();
      };
    } catch {
      startPolling();
    }
  }, [closeStream, handleStatus, startPolling, waitAndReload, step]);

  // Adopción de un update en vuelo: antes solo se cambiaba la fase, sin
  // stream ni polling, y el modal (que no se deja cerrar mientras está
  // ocupado) se quedaba en "progreso" para siempre (#451).
  useEffect(() => {
    if (!adopt) return;
    seenRef.current = true;
    getProvider().getVersion()
      .then((v) => { if (typeof v.uptime_sec === 'number') uptimeRef.current = v.uptime_sec; })
      .catch(() => { /* sin baseline: el primer uptime menor recarga */ });
    startStream();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [adopt]);

  const apply = async () => {
    if (!ackDown || !plan?.canApply) return;
    setPhaseBoth('progress');
    startStream();
    try {
      const v = await getProvider().getVersion();
      if (typeof v.uptime_sec === 'number') uptimeRef.current = v.uptime_sec;
    } catch { /* sin baseline: el primer uptime menor recarga */ }
    // El apply del servidor descarga+valida de forma síncrona y toca el flag
    // .restart-me; el stream reporta el progreso mientras tanto.
    void getProvider()
      .applyUpdate()
      .catch((e: unknown) => {
        closeStream();
        const code = (e as { status?: number } | null)?.status === 409 ? 'already_updating' : 'update_failed';
        setErrorCode(code);
        setPhaseBoth('error');
      });
  };

  const busy = phase === 'progress' || phase === 'restarting';

  // No permitir cerrar mientras el update está en vuelo (Esc/overlay).
  const handleClose = () => { if (!busy) onClose(); };

  const loadingNode = (
    <ModalBox onClose={handleClose} label={t('uz_title')}>
      <h3>{t('uz_title')}</h3>
      <div className="empty" role="status">{t('loading')}</div>
    </ModalBox>
  );

  if (loading) return loadingNode;
  if (!status || !plan) {
    return (
      <ModalBox onClose={handleClose} label={t('uz_title')}>
        <h3>{t('uz_title')}</h3>
        <div className="uz-error">
          <div className="uz-error-title">{t('ab_upderr')}</div>
          <div className="m-actions">
            <button type="button" className="btn" onClick={onClose}>{t('uz_close')}</button>
          </div>
        </div>
      </ModalBox>
    );
  }

  const failChecks = plan.checks.filter((c) => c.status === 'fail');
  // Los avisos también se enseñan aquí, y no solo lo que bloquea: el caso que
  // los trajo es un helper root que no es el de esta versión (#290), que es
  // justo lo que hay que saber ANTES de pulsar, porque actualizar desde aquí
  // no lo arregla (hace falta volver a pasar el instalador).
  const warnChecks = plan.checks.filter((c) => c.status === 'warn');
  const activeIdx = STEP_ORDER.indexOf(step);

  return (
    <ModalBox onClose={handleClose} label={t('uz_title')} xlarge>
      <h3>{t('uz_title')}</h3>

      {phase === 'confirm' && (
        <>
          <p className="desc">{t('uz_confirm')}</p>
          <div className="uz-versions">
            <div className="uz-ver-col">
              <span className="uz-ver-label">{t('uz_current')}</span>
              <span className="uz-ver">{status.current || ''}</span>
            </div>
            <span className="uz-arrow" aria-hidden="true">→</span>
            <div className="uz-ver-col">
              <span className="uz-ver-label">{t('uz_latest')}</span>
              <span className="uz-ver uz-latest">{status.latest || ''}</span>
            </div>
          </div>
          {status.releaseNotes && (
            <div className="uz-notes">
              <div className="uz-notes-title">{t('uz_notes_title')}</div>
              {cleanNoteLines(status.releaseNotes).map((line, i) => {
                const h = line.match(/^(#{1,3})\s+(.*)$/);
                if (h) return <div key={i} className="uz-notes-h">{h[2]}</div>;
                const b = line.match(/^[-*]\s+(.*)$/);
                if (b) return <div key={i} className="uz-notes-li">{b[1]}</div>;
                return <div key={i} className="uz-notes-p">{line}</div>;
              })}
              {status.releaseUrl && (
                <a className="uz-link" href={status.releaseUrl} target="_blank" rel="noopener noreferrer">
                  {t('uz_release_url')} ↗
                </a>
              )}
            </div>
          )}
          {(failChecks.length > 0 || warnChecks.length > 0) && (
            <div className="uz-checks" role="alert">
              {failChecks.map((c) => (
                <div key={c.id}>✗ {c.summary}</div>
              ))}
              {warnChecks.map((c) => (
                <div key={c.id} style={{ color: 'var(--warn)' }}>⚠ {c.summary}</div>
              ))}
            </div>
          )}
          <div className="uz-down">
            <input type="checkbox" id="uz-ack" aria-label={t('uz_down')} checked={ackDown} onChange={(e) => setAckDown(e.target.checked)} />
            <span>{t('uz_down')}</span>
          </div>
          <div className="m-actions">
            <button type="button" className="btn" onClick={onClose}>{t('uz_cancel')}</button>
            <button type="button" className="btn primary" disabled={!ackDown || !plan.canApply} onClick={() => { void apply(); }}>
              <IconDownload size={14} /> {t('uz_start', { v: status.latest || '' })}
            </button>
          </div>
        </>
      )}

      {phase === 'progress' && (
        <div className="uz-progress" role="status">
          <ul className="uz-steps">
            {STEP_ORDER.map((s) => {
              const idx = STEP_ORDER.indexOf(s);
              const done = activeIdx > idx || step === 'restarting';
              const active = activeIdx === idx && step !== 'restarting';
              return (
                <li key={s} className={done ? 'done' : active ? 'active' : ''}>
                  {done ? <IconCheck size={13} /> : active ? <IconRefresh size={13} className="spin" /> : <span className="uz-step-dot">○</span>}
                  <span>{t(`uz_step_${s}`)}</span>
                </li>
              );
            })}
          </ul>
          <div className="uz-bar-label">{t(`uz_step_${step}`)} · {pct}%</div>
          <div className="uz-bar">
            <div className="uz-bar-fill" style={{ width: `${pct}%` }} />
          </div>
          <p className="uz-hint">{t('uz_close_hint')}</p>
        </div>
      )}

      {phase === 'restarting' && (
        <div className="uz-restarting" role="status">
          <IconRefresh size={30} className="spin" />
          <span className="uz-restart-title">{t('uz_restarting')}</span>
          <span className="uz-hint">{t('uz_reload')}</span>
        </div>
      )}

      {phase === 'error' && (
        <div className="uz-error">
          <div className="uz-error-title">{t('uz_failed')}</div>
          {errorCode && <div className="uz-error-code">{errorCode}</div>}
          <div className="m-actions">
            <button type="button" className="btn" onClick={onClose}>{t('uz_close')}</button>
          </div>
        </div>
      )}
    </ModalBox>
  );
}
