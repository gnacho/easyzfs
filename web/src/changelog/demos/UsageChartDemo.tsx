// 2.9.28: el gráfico de uso a 30 días de cada pool (el componente real,
// UsageChart) dibujándose día a día con una serie de muestra.
import { Badge, Meter } from '../../components/ui';
import { IconPool } from '../../components/icons';
import { UsageChart } from '../../components/UsageChart';
import { useDemoClock, useReleaseText } from '../useDemoClock';

const DAY = 86400;
// Serie fija de 30 días: crece despacio con algún escalón (copias, limpiezas).
const POINTS = Array.from({ length: 30 }, (_, i) => {
  const base = 61 + i * 0.24 + Math.sin(i * 1.3) * 0.5 + (i > 18 ? 1.2 : 0) - (i > 24 ? 0.8 : 0);
  return { ts: 1_766_000_000 + i * DAY, value: Math.round(base * 10) / 10 };
});
const STEPS = 40;

export function UsageChartDemo() {
  const tx = useReleaseText('2.9.28').demo;
  const s = useDemoClock(STEPS, 110);
  const n = Math.min(POINTS.length, s + 2);
  const pts = POINTS.slice(0, n);
  const last = pts[pts.length - 1].value;

  return (
    <div className="cld">
      <div className="cld-pool">
        <IconPool size={16} />
        <b className="mono">tank</b>
        <Badge tone="ok" dot={false}>ONLINE</Badge>
        <span className="cld-t2 grow mono" style={{ textAlign: 'right' }}>{(last * 0.1).toFixed(1)} / 10 TB {tx.used}</span>
      </div>
      <Meter pct={last} />
      <div className="cld-chart">
        <UsageChart points={pts} days={n} width={300} height={70} />
      </div>
    </div>
  );
}
