// 2.10.0: la actualización semanal instala, comprueba que la app responde y,
// si no, vuelve a la versión anterior. Dos pasadas: una que sale bien y otra
// en la que la versión nueva no arranca. El estado final es la vuelta atrás.
import { Switch } from '../../components/ui';
import { IconCheck, IconWarn } from '../../components/icons';
import { fill, useDemoClock, useReleaseText } from '../useDemoClock';
import { StepIcon } from './parts';
import type { StepState } from './parts';

const RUN = 12;
const RUNS = [
  { from: '2.10.0', to: '2.10.1', ok: true },
  { from: '2.10.1', to: '2.10.2', ok: false },
];

export function AutoUpdateDemo() {
  const tx = useReleaseText('2.10.0').demo;
  const step = useDemoClock(RUN * RUNS.length, 420);
  const run = RUNS[Math.floor(step / RUN)];
  const s = step % RUN;
  const labels = [tx.s_check, tx.s_get, tx.s_restart, tx.s_alive];

  const state = (i: number): StepState => {
    const start = 1 + i * 2;
    if (s < start) return 'pending';
    if (s === start) return 'running';
    if (i === labels.length - 1 && !run.ok) return 'fail';
    return 'ok';
  };
  const done = s >= 1 + labels.length * 2;

  return (
    <div className="cld">
      <div className="cld-row">
        <div className="grow">
          <div className="cld-t1">{tx.toggle}</div>
          <div className="cld-t2">{tx.toggle_d}</div>
        </div>
        <Switch checked onChange={() => undefined} ariaLabel={tx.toggle} />
      </div>
      <div className="cld-ver mono">v{run.from} → v{run.to}</div>
      <ol className="cld-steps">
        {labels.map((l, i) => (
          <li key={l} className={state(i)}><StepIcon state={state(i)} /><span>{l}</span></li>
        ))}
      </ol>
      {done && (run.ok ? (
        <div className="cld-result ok"><IconCheck size={13} /><span>{fill(tx.ok, { v: run.to })}</span></div>
      ) : (
        <div className="cld-result warn">
          <IconWarn size={15} />
          <span>{fill(tx.fail, { n: run.to, v: run.from })}<small>{tx.skip}</small></span>
        </div>
      ))}
    </div>
  );
}
