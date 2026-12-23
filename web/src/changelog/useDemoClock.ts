// Reloj de las demos del registro de cambios (#435), mismo patrón que las
// Novedades de NetPulse: un contador que avanza cada `ms` y vuelve a cero.
// Con movimiento reducido (preferencia del SO o el interruptor de Ajustes) no
// hay reloj: devuelve siempre el último paso, que cada demo dibuja como su
// estado final. El texto de la versión ya cuenta el cambio.
import { useEffect, useState } from 'react';
import { getCurrentLang } from '../ui/i18n';
import { useApp } from '../ui/store';
import { getReduceMotion } from '../ui/theme';
import { CHANGELOG_TEXTS } from './texts';
import type { Version } from './texts';

const MQ = '(prefers-reduced-motion: reduce)';

export function useReducedMotion(): boolean {
  const [os, setOs] = useState(() => window.matchMedia?.(MQ).matches ?? false);
  useEffect(() => {
    const mq = window.matchMedia?.(MQ);
    if (!mq) return;
    const on = () => setOs(mq.matches);
    mq.addEventListener('change', on);
    return () => mq.removeEventListener('change', on);
  }, []);
  return os || getReduceMotion();
}

export function useDemoClock(steps: number, ms = 320): number {
  const reduce = useReducedMotion();
  const [step, setStep] = useState(0);
  useEffect(() => {
    if (reduce) return;
    const id = window.setInterval(() => setStep((s) => (s + 1) % steps), ms);
    return () => window.clearInterval(id);
  }, [reduce, steps, ms]);
  return reduce ? steps - 1 : step;
}

// Textos de una versión en el idioma activo. useApp() suscribe el componente
// a los cambios de idioma.
export function useReleaseText<V extends Version>(v: V) {
  useApp();
  return CHANGELOG_TEXTS[getCurrentLang()][v];
}

export function fill(s: string, vars: Record<string, string | number>): string {
  let out = s;
  for (const [k, v] of Object.entries(vars)) out = out.replaceAll(`{${k}}`, String(v));
  return out;
}
