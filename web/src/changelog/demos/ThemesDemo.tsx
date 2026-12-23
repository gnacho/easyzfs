// 2.9.22: los cuatro temas. La tarjeta de muestra es la misma, con las clases
// reales (.card, .badge, .meter, .btn), dentro de un contenedor con el
// data-theme de cada tema, así que se pinta con su CSS de verdad. Con
// movimiento reducido se ven los cuatro a la vez.
import { Badge, Meter } from '../../components/ui';
import { useDemoClock, useReducedMotion, useReleaseText } from '../useDemoClock';

const HOLD = 6;
const THEMES = [
  { id: 'light', key: 'classic' },
  { id: 'modern-dark', key: 'modern' },
  { id: 'phosphor', key: 'phosphor' },
  { id: 'brutalist', key: 'brutalist' },
] as const;

function Sample({ theme, label, compact }: { theme: string; label: string; compact?: boolean }) {
  const tx = useReleaseText('2.9.22').demo;
  if (compact) {
    return (
      <div className="cld-theme" data-theme={theme}>
        <div className="cld-theme-name">{label}</div>
        <div className="card pad">
          <b>{tx.pool}</b>
          <Meter pct={62} />
          <div className="cld-row tight" style={{ marginTop: 10 }}>
            <Badge tone="ok" dot={false}>{tx.healthy}</Badge>
            <button type="button" className="btn sm primary" tabIndex={-1}>{tx.scrub}</button>
          </div>
        </div>
      </div>
    );
  }
  return (
    <div className="cld-theme" data-theme={theme}>
      <div className="card pad">
        <div className="cld-row tight">
          <b className="grow">{tx.pool}</b>
          <Badge tone="ok" dot={false}>{tx.healthy}</Badge>
        </div>
        <Meter pct={62} />
        <div className="cld-row tight" style={{ marginTop: 10 }}>
          <span className="cld-t2 grow">{label}</span>
          <button type="button" className="btn sm primary" tabIndex={-1}>{tx.scrub}</button>
        </div>
      </div>
    </div>
  );
}

export function ThemesDemo() {
  const tx = useReleaseText('2.9.22').demo;
  const reduce = useReducedMotion();
  const s = useDemoClock(THEMES.length * HOLD, 450);
  const cur = THEMES[Math.floor(s / HOLD)];

  if (reduce) {
    return (
      <div className="cld cld-themes-grid">
        {THEMES.map((th) => <Sample key={th.id} theme={th.id} label={tx[th.key]} compact />)}
      </div>
    );
  }
  return (
    <div className="cld">
      <div className="cld-tabs">
        {THEMES.map((th) => (
          <span key={th.id} className={th.id === cur.id ? 'on' : ''}>{tx[th.key]}</span>
        ))}
      </div>
      <Sample theme={cur.id} label={tx[cur.key]} />
    </div>
  );
}
