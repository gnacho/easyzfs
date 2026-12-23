// Registro de cambios interno (#435): una entrada por versión, de la más nueva
// a la más antigua. Añadir una versión es añadir su entrada aquí, sus textos en
// texts.ts (castellano e inglés) y una demo en demos/. Las demos usan las clases
// y componentes reales de la app con datos de muestra, nunca capturas: así
// siguen al tema y al idioma.
import type { ComponentType } from 'react';
import type { Version } from './texts';
import { AutoUpdateDemo } from './demos/AutoUpdateDemo';
import { TotpReplayDemo } from './demos/TotpReplayDemo';
import { ProxMenuxDemo } from './demos/ProxMenuxDemo';
import { PublicVersionDemo } from './demos/PublicVersionDemo';
import { TempThresholdsDemo } from './demos/TempThresholdsDemo';
import { PowerOffDemo } from './demos/PowerOffDemo';
import { UsageChartDemo } from './demos/UsageChartDemo';
import { ImportPoolDemo } from './demos/ImportPoolDemo';
import { ChannelsDemo } from './demos/ChannelsDemo';
import { ThemesDemo } from './demos/ThemesDemo';

export interface ChangelogEntry {
  version: Version;
  // Fecha de publicación (AAAA-MM-DD); vacía mientras la versión no se corta.
  date: string;
  Demo: ComponentType;
}

export const CHANGELOG: ChangelogEntry[] = [
  { version: '2.10.0', date: '2026-12-23', Demo: AutoUpdateDemo },
  { version: '2.9.37', date: '2026-12-19', Demo: TotpReplayDemo },
  { version: '2.9.35', date: '2026-12-15', Demo: ProxMenuxDemo },
  { version: '2.9.33', date: '2026-12-12', Demo: PublicVersionDemo },
  { version: '2.9.32', date: '2026-12-07', Demo: TempThresholdsDemo },
  { version: '2.9.29', date: '2026-10-13', Demo: PowerOffDemo },
  { version: '2.9.28', date: '2026-10-13', Demo: UsageChartDemo },
  { version: '2.9.24', date: '2026-09-24', Demo: ImportPoolDemo },
  { version: '2.9.23', date: '2026-09-13', Demo: ChannelsDemo },
  { version: '2.9.22', date: '2026-09-08', Demo: ThemesDemo },
];
