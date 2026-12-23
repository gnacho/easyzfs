// Piezas comunes de las demos del registro de cambios.
import { IconCheck, IconX } from '../../components/icons';

export type StepState = 'pending' | 'running' | 'ok' | 'fail';

export function StepIcon({ state }: { state: StepState }) {
  if (state === 'running') return <span className="cld-spin" />;
  if (state === 'ok') return <span className="cld-sico ok"><IconCheck size={11} /></span>;
  if (state === 'fail') return <span className="cld-sico err"><IconX size={11} strokeWidth={3} /></span>;
  return <span className="cld-sico" />;
}

// Interpolación lineal acotada entre a y b según el avance p (0..1).
export function lerp(a: number, b: number, p: number): number {
  return a + (b - a) * Math.max(0, Math.min(1, p));
}

// Parte de un texto que se "teclea" en el paso s, empezando en from y
// terminando en to (pasos incluidos).
export function typed(text: string, s: number, from: number, to: number): string {
  if (s < from) return '';
  if (s >= to) return text;
  return text.slice(0, Math.ceil(((s - from + 1) / (to - from + 1)) * text.length));
}
