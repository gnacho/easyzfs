// 2.9.32: tres discos se calientan durante un scrub y cada uno se mide con los
// límites de su tipo. El NVMe a 78 °C sigue en normal; el disco duro a 66 °C ya
// es crítico. Con un único umbral los tres habrían avisado.
import { Badge } from '../../components/ui';
import type { Tone } from '../../components/ui';
import { fill, useDemoClock, useReleaseText } from '../useDemoClock';
import { lerp } from './parts';

const DISKS = [
  { cls: 'HDD', dev: 'sda', model: 'WD Red Plus 4TB', from: 50, to: 66, w: 60, c: 65 },
  { cls: 'SSD', dev: 'sdd', model: 'Samsung 870 EVO', from: 47, to: 72, w: 70, c: 75 },
  { cls: 'NVMe', dev: 'nvme0n1', model: 'WD SN770', from: 58, to: 78, w: 80, c: 85 },
];
const MIN = 30, MAX = 90;
const pos = (v: number) => `${((v - MIN) / (MAX - MIN)) * 100}%`;
const STEPS = 18;

export function TempThresholdsDemo() {
  const tx = useReleaseText('2.9.32').demo;
  const s = useDemoClock(STEPS, 280);
  const p = s / 12;

  return (
    <div className="cld">
      <div className="cld-t2"><span className="cld-pulse" />{tx.scrub} · tank</div>
      {DISKS.map((d) => {
        const v = Math.round(lerp(d.from, d.to, p));
        const tone: Tone = v >= d.c ? 'err' : v >= d.w ? 'warn' : 'ok';
        const label = tone === 'err' ? tx.crit : tone === 'warn' ? tx.warn : tx.ok;
        return (
          <div className="cld-temp" key={d.dev}>
            <div className="cld-row tight">
              <b className="mono">{d.dev}</b>
              <span className="cld-cls">{d.cls}</span>
              <span className="cld-t2 grow cld-ell">{d.model}</span>
              <b className={`mono cld-tv ${tone}`}>{v} °C</b>
              <Badge tone={tone} dot={false}>{label}</Badge>
            </div>
            <div className="cld-tbar">
              <i className={tone} style={{ width: pos(v) }} />
              <span className="w" style={{ left: pos(d.w) }} />
              <span className="c" style={{ left: pos(d.c) }} />
            </div>
            <div className="cld-t3 mono">{fill(tx.limits, { w: d.w, c: d.c })}</div>
          </div>
        );
      })}
    </div>
  );
}
