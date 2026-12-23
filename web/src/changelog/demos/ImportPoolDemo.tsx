// 2.9.24: el aviso de pool conocido que no está importado, con su botón para
// importarlo; se confirma escribiendo el nombre y el pool vuelve.
import { Badge } from '../../components/ui';
import { IconCheck, IconError, IconPool } from '../../components/icons';
import { fill, useDemoClock, useReleaseText } from '../useDemoClock';
import { typed } from './parts';

const POOL = 'backup';
const STEPS = 19;

export function ImportPoolDemo() {
  const tx = useReleaseText('2.9.24').demo;
  const s = useDemoClock(STEPS, 320);
  const asking = s >= 3 && s <= 11;
  const name = typed(POOL, s, 5, 9);
  const done = s >= 12;

  return (
    <div className="cld">
      {!done && (
        <div className="cld-banner err">
          <IconError size={16} />
          <span className="grow">{fill(tx.banner, { p: POOL })}</span>
          <button type="button" className={`btn sm${s === 2 ? ' cld-press' : ''}`} tabIndex={-1}>{tx.import}</button>
        </div>
      )}
      {asking && (
        <div className="cld-confirm">
          <div className="cld-pool sel">
            <span className="cld-radio on" />
            <b className="mono">{POOL}</b>
            <span className="cld-t2">mirror · 2 × 8 TB</span>
            <Badge tone="ok" dot={false}>ONLINE</Badge>
          </div>
          <div className="cld-t2">{fill(tx.confirm, { p: POOL })}</div>
          <div className="cld-input mono">{name}<span className="cld-caret" /></div>
          <div className="cld-row end">
            <button type="button" className={`btn sm primary${s === 11 ? ' cld-press' : ''}`} tabIndex={-1}
              disabled={name !== POOL}>{tx.import}</button>
          </div>
        </div>
      )}
      {done && (
        <>
          <div className="cld-result ok"><IconCheck size={13} /><span>{fill(tx.done, { p: POOL })}</span></div>
          <div className="cld-pool">
            <IconPool size={16} />
            <b className="mono">{POOL}</b>
            <Badge tone="ok" dot={false}>ONLINE</Badge>
            <span className="cld-t2 grow mono" style={{ textAlign: 'right' }}>5.1 / 8 TB</span>
          </div>
        </>
      )}
    </div>
  );
}
