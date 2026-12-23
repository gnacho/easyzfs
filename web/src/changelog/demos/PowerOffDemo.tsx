// 2.9.29: apagar un disco del pool desde su fila. Hay que escribir su nombre
// para confirmar; después el disco queda apagado y el pool, degradado.
import { Badge } from '../../components/ui';
import { IconDisk, IconPower } from '../../components/icons';
import { fill, useDemoClock, useReleaseText } from '../useDemoClock';
import { typed } from './parts';

const DEV = 'sdc';
const STEPS = 17;

export function PowerOffDemo() {
  const tx = useReleaseText('2.9.29').demo;
  const s = useDemoClock(STEPS, 340);
  const asking = s >= 3 && s <= 9;
  const name = typed(DEV, s, 4, 6);
  const off = s >= 10;

  return (
    <div className="cld">
      <div className="cld-disk">
        <IconDisk size={18} />
        <div className="grow">
          <div className="cld-t1 mono">{DEV}</div>
          <div className="cld-t2">WDC WD40EFRX · 4 TB · tank</div>
        </div>
        {off
          ? <Badge tone="warn" dot={false}>OFF</Badge>
          : <Badge tone="ok" dot={false}>ONLINE</Badge>}
        <button type="button" className={`btn sm${s === 2 ? ' cld-press' : ''}`} tabIndex={-1} aria-label={tx.power}>
          <IconPower size={14} />
        </button>
      </div>
      {asking && (
        <div className="cld-confirm">
          <div className="cld-t2">{fill(tx.confirm, { d: DEV })}</div>
          <div className="cld-input mono">{name}<span className="cld-caret" /></div>
          <div className="cld-row end">
            <button type="button" className={`btn sm solid-danger${s === 8 ? ' cld-press' : ''}`} tabIndex={-1}
              disabled={name !== DEV}>{tx.power}</button>
          </div>
        </div>
      )}
      {off && (
        <>
          <div className="cld-pool">
            <b className="mono">tank</b>
            <Badge tone="warn" dot={false}>DEGRADED</Badge>
          </div>
          <div className="cld-result warn"><IconPower size={14} /><span>{tx.off}</span></div>
        </>
      )}
    </div>
  );
}
