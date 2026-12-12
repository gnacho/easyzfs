// Contexto de la página que embebe la UI (issue #181).
//
// ProxMenux Monitor puede abrir EasyZFS en una pestaña de su página Storage, a
// través de una pasarela propia. En la primera carga pasa su tema y su idioma
// en la URL (?proxmenux_theme=light|dark&proxmenux_lang=<código>) y, cuando el
// usuario los cambia, envía al iframe un postMessage
// {type: 'proxmenux:context', theme, lang}. Documentado en
// https://github.com/MacRimi/ProxMenux/blob/develop/plugins/README.md
//
// Aquí se traduce ese contexto a las dos señales que ya entiende la UI: el tema
// del entorno (theme.setEmbedDark) y el idioma del entorno (i18n.setEmbedLang).
// Las dos solo actúan cuando el usuario no ha elegido nada ('system' y 'auto'),
// así que una preferencia fijada dentro de EasyZFS nunca se pisa. Nada se
// persiste: al abrir la app por su propia dirección, el contexto no existe.
import { setEmbedDark } from './theme';
import { setEmbedLang } from './i18n';

export interface EmbedContext {
  theme?: 'light' | 'dark';
  lang?: 'es' | 'en';
}

// ¿La página está dentro de un iframe? El acceso a window.top puede lanzar en
// navegadores antiguos con documentos de otro origen: eso ya significa que sí.
export function isEmbedded(): boolean {
  try {
    return window.self !== window.top;
  } catch {
    return true;
  }
}

// Solo hay catálogo español e inglés: cualquier otro idioma del Monitor (de,
// fr, it, pt, ru, sk, sv) cae en inglés, igual que el fallback del navegador.
export function normalizeLang(code: unknown): 'es' | 'en' | undefined {
  if (typeof code !== 'string' || code === '') return undefined;
  return code.toLowerCase().startsWith('es') ? 'es' : 'en';
}

function normalizeTheme(value: unknown): 'light' | 'dark' | undefined {
  return value === 'light' || value === 'dark' ? value : undefined;
}

export function parseEmbedQuery(search: string): EmbedContext {
  const q = new URLSearchParams(search);
  return {
    theme: normalizeTheme(q.get('proxmenux_theme')),
    lang: normalizeLang(q.get('proxmenux_lang')),
  };
}

export function parseEmbedMessage(data: unknown): EmbedContext | null {
  if (typeof data !== 'object' || data === null) return null;
  const msg = data as Record<string, unknown>;
  if (msg.type !== 'proxmenux:context') return null;
  return { theme: normalizeTheme(msg.theme), lang: normalizeLang(msg.lang) };
}

export function applyEmbedContext(ctx: EmbedContext): void {
  if (ctx.theme) setEmbedDark(ctx.theme === 'dark');
  if (ctx.lang) setEmbedLang(ctx.lang);
}

// Arranque: aplica el contexto de la URL y queda escuchando los cambios. No
// hace nada fuera de un iframe, y solo atiende mensajes de la página que
// embebe, nunca de otros marcos.
export function startEmbedContext(): void {
  if (!isEmbedded()) return;
  applyEmbedContext(parseEmbedQuery(window.location.search));
  window.addEventListener('message', (ev: MessageEvent) => {
    if (ev.source !== window.parent) return;
    const ctx = parseEmbedMessage(ev.data);
    if (ctx) applyEmbedContext(ctx);
  });
}
