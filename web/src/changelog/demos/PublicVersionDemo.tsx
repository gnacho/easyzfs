// 2.9.33: /api/public/version contesta sin sesión con nombre y versión; el
// resto de la API sigue pidiendo sesión (401).
import { useDemoClock, useReleaseText } from '../useDemoClock';
import { typed } from './parts';

const CMD1 = 'curl -s https://nas:8443/api/public/version';
const OUT1 = '{"name":"EasyZFS","version":"2.9.33"}';
const CMD2 = 'curl -s -o /dev/null -w "%{http_code}" https://nas:8443/api/version';
const OUT2 = '401';
const STEPS = 30;

export function PublicVersionDemo() {
  const tx = useReleaseText('2.9.33').demo;
  const s = useDemoClock(STEPS, 200);
  const c1 = typed(CMD1, s, 0, 7);
  const c2 = typed(CMD2, s, 12, 20);

  return (
    <div className="cld cld-term mono">
      <div><span className="cld-prompt">$</span> {c1}{s <= 7 && <span className="cld-caret" />}</div>
      {s >= 8 && <div className="cld-out ok">{OUT1}</div>}
      {s >= 9 && <div className="cld-note"># {tx.public_note}</div>}
      {s >= 12 && <div><span className="cld-prompt">$</span> {c2}{s <= 20 && <span className="cld-caret" />}</div>}
      {s >= 21 && <div className="cld-out err">{OUT2}</div>}
      {s >= 22 && <div className="cld-note"># {tx.private_note}</div>}
    </div>
  );
}
