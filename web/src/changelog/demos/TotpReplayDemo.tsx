// 2.9.37: el mismo código 2FA, tecleado otra vez dentro de sus 30 segundos,
// se rechaza. Primero entra, después el segundo intento choca.
import { IconCheck, IconError } from '../../components/icons';
import { useDemoClock, useReleaseText } from '../useDemoClock';

const CODE = '482913';
const STEPS = 26;

export function TotpReplayDemo() {
  const tx = useReleaseText('2.9.37').demo;
  const s = useDemoClock(STEPS, 240);
  const second = s >= 11;
  const n = second ? Math.min(6, s - 10) : Math.min(6, s + 1);
  const accepted = s >= 6;
  const rejected = s >= 17;
  // Segundos que le quedan al código: avanza con la demo, para que se vea que
  // sigue dentro de su ventana cuando se rechaza.
  const left = Math.max(1, 24 - Math.floor(s * 0.6));

  return (
    <div className="cld">
      <div className="cld-t2">{tx.label}</div>
      <div className={`cld-otp${rejected ? ' err' : !second && accepted ? ' ok' : ''}`}>
        {CODE.split('').map((c, i) => (
          <span key={i} className={i < n ? 'on' : ''}>{i < n ? c : ''}</span>
        ))}
      </div>
      <div className="cld-otp-ttl mono"><i style={{ width: `${(left / 30) * 100}%` }} />{left} s</div>
      {accepted && (
        <div className="cld-result ok"><IconCheck size={13} /><span>{tx.ok}</span></div>
      )}
      {second && <div className="cld-t2">{tx.again}</div>}
      {rejected && (
        <div className="cld-result err"><IconError size={15} /><span>{tx.rejected}</span></div>
      )}
    </div>
  );
}
