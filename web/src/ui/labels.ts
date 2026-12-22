// labels.ts — traducción de estados crudos de ZFS a texto humano i18n.
// Fuente única: cualquier estado que venga del backend (pool/vdev/smart).
import type { I18nKey, TFunc } from './i18n';

const STATUS_KEY: Record<string, I18nKey> = {
  ONLINE: 'st_online',
  DEGRADED: 'st_degraded',
  FAULTED: 'st_faulted',
  OFFLINE: 'st_offline',
  UNAVAIL: 'st_unavail',
  REMOVED: 'st_removed',
  CANT_OPEN: 'st_cant_open',
  // SUSPENDED (pool colgado por fallo de E/S) y SPLIT los imprime libzfs
  // igual que los demás; faltaban aquí y salían en crudo.
  SUSPENDED: 'st_suspended',
  SPLIT: 'st_split',
};

// statusLabel — 'DEGRADED' → 'Degradado' (según idioma); desconocidos pasan tal cual.
export function statusLabel(s: string, t: TFunc): string {
  const k = STATUS_KEY[s];
  return k ? t(k) : s;
}
