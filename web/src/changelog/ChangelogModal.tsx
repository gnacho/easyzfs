// Registro de cambios interno (#435): las últimas versiones relevantes, cada
// una con su resumen, sus cambios clave contados para quien usa la app y una
// demo animada de su cambio principal. Va dentro del binario, así que funciona
// sin conexión y en modo demo, y corresponde a la versión instalada.
import { useEffect, useRef, useState } from 'react';
import type { ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { ModalBox } from '../components/Modal';
import { Badge } from '../components/ui';
import { IconExternal, IconX } from '../components/icons';
import { getCurrentLang } from '../ui/i18n';
import { useApp } from '../ui/store';
import { RELEASES_URL } from '../ui/releasecheck';
import { CHANGELOG } from './registry';
import { CHANGELOG_TEXTS } from './texts';
import { useReducedMotion } from './useDemoClock';

const anchor = (v: string) => `cl-v${v.replace(/\./g, '-')}`;

function fmtDate(iso: string, lang: 'es' | 'en'): string {
  const [y, m, d] = iso.split('-').map(Number);
  return new Date(y, m - 1, d).toLocaleDateString(lang === 'es' ? 'es-ES' : 'en-GB',
    { day: 'numeric', month: 'long', year: 'numeric' });
}

// Monta la demo solo mientras está a la vista: diez relojes a la vez no hacen
// falta, y al volver a ella empieza desde el principio. La demo es decorativa
// (lo que cuenta ya está en el texto): inert la saca del foco y del lector.
function DemoFrame({ root, children }: { root: React.RefObject<HTMLDivElement | null>; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const [visible, setVisible] = useState(false);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof IntersectionObserver === 'undefined') { setVisible(true); return; }
    const io = new IntersectionObserver(([e]) => setVisible(e.isIntersecting),
      { root: root.current, rootMargin: '120px 0px' });
    io.observe(el);
    return () => io.disconnect();
  }, [root]);
  return (
    <div className="cl-demo-stage" ref={ref} inert aria-hidden="true">
      {visible ? children : null}
    </div>
  );
}

export default function ChangelogModal({ installed, onClose }: { installed?: string; onClose: () => void }) {
  const { t } = useApp();
  const lang = getCurrentLang();
  const texts = CHANGELOG_TEXTS[lang];
  const reduce = useReducedMotion();
  const bodyRef = useRef<HTMLDivElement>(null);
  const current = installed?.replace(/^v/, '');

  const jump = (v: string) => {
    const body = bodyRef.current;
    const el = body?.querySelector<HTMLElement>(`#${anchor(v)}`);
    if (body && el) body.scrollTo({ top: el.offsetTop - body.offsetTop, behavior: reduce ? 'auto' : 'smooth' });
  };

  // Portal a <body>: se abre desde Ajustes, dentro de <main>, y allí la barra
  // de navegación móvil quedaría por encima del overlay.
  return createPortal(
    <ModalBox xlarge className="cl-modal" label={t('cl_title')} onClose={onClose}>
      <div className="cl-head">
        <div className="cl-headtxt">
          <h3>{t('cl_title')}</h3>
          <p className="desc">{t('cl_sub')}</p>
        </div>
        <button type="button" className="cl-x" onClick={onClose} aria-label={t('cl_close')} title={t('cl_close')}>
          <IconX size={18} />
        </button>
      </div>

      <nav className="cl-jump" aria-label={t('cl_jump')}>
        {CHANGELOG.map((e) => (
          <button type="button" key={e.version} className={e.version === current ? 'on' : ''} onClick={() => jump(e.version)}>
            v{e.version}
          </button>
        ))}
      </nav>

      <div className="cl-body" ref={bodyRef}>
        {CHANGELOG.map(({ version, date, Demo }, i) => {
          const tx = texts[version];
          return (
            <section className="cl-rel" id={anchor(version)} key={version} aria-labelledby={`${anchor(version)}-h`}>
              <header className="cl-relhead">
                <h4 id={`${anchor(version)}-h`} className="mono">v{version}</h4>
                {i === 0 && <Badge tone="ok" dot={false}>{t('cl_latest')}</Badge>}
                {version === current && <Badge tone="info" dot={false}>{t('cl_installed')}</Badge>}
                {date && <span className="cl-date">{fmtDate(date, lang)}</span>}
              </header>
              <p className="cl-sum">{tx.summary}</p>
              <div className="cl-grid">
                <ul className="cl-changes">
                  {tx.changes.map((c) => (
                    <li key={c.t}><b>{c.t}</b><span>{c.d}</span></li>
                  ))}
                </ul>
                <figure className="cl-demo">
                  <figcaption><span>{t('cl_headline')}</span>{tx.headline}</figcaption>
                  <DemoFrame root={bodyRef}><Demo /></DemoFrame>
                  <p className="cl-demo-note">{t('cl_demo_static')}</p>
                </figure>
              </div>
            </section>
          );
        })}

        <a className="cl-all" href={RELEASES_URL} target="_blank" rel="noreferrer">
          {t('cl_all')} <IconExternal size={13} />
        </a>
      </div>
    </ModalBox>,
    document.body,
  );
}
