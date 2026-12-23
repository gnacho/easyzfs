// 2.9.35: EasyZFS abierto como plugin dentro de ProxMenux Monitor, con la
// identidad de ProxMenux y el rol de solo lectura, que no deja cambiar nada.
import { Badge, Meter } from '../../components/ui';
import { IconLock, IconPool } from '../../components/icons';
import { useDemoClock, useReleaseText } from '../useDemoClock';

const STEPS = 15;

export function ProxMenuxDemo() {
  const tx = useReleaseText('2.9.35').demo;
  const s = useDemoClock(STEPS, 380);
  const nav = Math.min(2, s);
  const loaded = s >= 3;
  const pressed = s === 9;
  const denied = s >= 10;

  return (
    <div className="cld cld-host">
      <div className="cld-hostbar">
        <b>{tx.host}</b>
        <span className="cld-url mono">/plugins/easyzfs/</span>
      </div>
      <div className="cld-hostbody">
        <ul className="cld-hostnav">
          {[tx.nav_1, tx.nav_2, tx.nav_3].map((l, i) => (
            <li key={l} className={i === nav ? 'on' : ''}>{l}</li>
          ))}
          <li className={`sub${loaded ? ' on' : ''}`}>EasyZFS</li>
        </ul>
        <div className={`cld-hostmain${loaded ? ' in' : ''}`}>
          {loaded && (
            <>
              <div className="cld-row tight">
                <span className="cld-user mono">viewer</span>
                <Badge tone="info" dot={false}><IconLock size={11} /> {tx.role}</Badge>
              </div>
              <div className="cld-pool">
                <IconPool size={16} />
                <b className="mono">tank</b>
                <Badge tone="ok" dot={false}>ONLINE</Badge>
                <span className="cld-t2 mono">62 %</span>
              </div>
              <Meter pct={62} />
              <button type="button" className={`btn sm primary${pressed ? ' cld-press' : ''}`} tabIndex={-1}>{tx.action}</button>
              {denied && <div className="cld-result err"><span className="mono">403</span><span>{tx.denied}</span></div>}
            </>
          )}
        </div>
      </div>
    </div>
  );
}
