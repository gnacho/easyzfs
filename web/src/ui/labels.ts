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
  // Estados exclusivos de los repuestos: zpool sustituye el estado real por
  // estos dos (zpool_main.c, rama isspare). Son SANOS, no un fallo.
  AVAIL: 'st_avail',
  INUSE: 'st_inuse',
};

// vdevHealthy — un dispositivo sin problema. 'AVAIL' (repuesto en espera) e
// 'INUSE' (repuesto ya cubriendo un hueco) cuentan como sanos: no son estados
// de avería, son los dos estados normales de un repuesto.
export function vdevHealthy(s: string): boolean {
  return s === 'ONLINE' || s === 'AVAIL' || s === 'INUSE';
}

// statusLabel — 'DEGRADED' → 'Degradado' (según idioma); desconocidos pasan tal cual.
export function statusLabel(s: string, t: TFunc): string {
  const k = STATUS_KEY[s];
  return k ? t(k) : s;
}
