// 2.9.23: canales de alertas en Ajustes. Se configura Telegram, se pulsa
// "Probar" y el aviso llega al chat.
import { Badge } from '../../components/ui';
import { IconBell, IconCheck, IconSend, IconWarn } from '../../components/icons';
import { useDemoClock, useReleaseText } from '../useDemoClock';
import { typed } from './parts';

const STEPS = 18;

export function ChannelsDemo() {
  const tx = useReleaseText('2.9.23').demo;
  const s = useDemoClock(STEPS, 330);
  const open = s >= 2;
  const token = typed('••••••••••••••', s, 3, 5);
  const chat = typed('-1002394817', s, 6, 8);
  const sent = s >= 10;
  const others = [
    { n: 'ntfy', on: true },
    { n: 'Gotify', on: false },
    { n: tx.email, on: true },
  ];

  return (
    <div className="cld">
      <div className="cld-chan">
        <div className="cld-row tight">
          <IconSend size={15} />
          <b className="grow">Telegram</b>
          {sent
            ? <Badge tone="ok" dot={false}><IconCheck size={10} /> {tx.sent}</Badge>
            : <Badge tone={open ? 'info' : 'warn'} dot={false}>{open ? tx.on : tx.off}</Badge>}
        </div>
        {open && (
          <div className="cld-form">
            <div className="cld-input mono">{token}</div>
            <div className="cld-input mono">{chat}</div>
            <div className="cld-row end">
              <button type="button" className={`btn sm${s === 9 ? ' cld-press' : ''}`} tabIndex={-1}>{tx.test}</button>
            </div>
          </div>
        )}
      </div>
      {others.map((o) => (
        <div className="cld-chan" key={o.n}>
          <div className="cld-row tight">
            <IconBell size={15} />
            <b className="grow">{o.n}</b>
            <Badge tone={o.on ? 'ok' : 'warn'} dot={false}>{o.on ? tx.on : tx.off}</Badge>
          </div>
        </div>
      ))}
      {sent && (
        <div className="cld-notif">
          <IconWarn size={15} />
          <div><b>EasyZFS</b><span>{tx.msg}</span></div>
        </div>
      )}
    </div>
  );
}
