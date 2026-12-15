// Ruta base de la app. En una instalación independiente es "/"; en modo
// integrado ProxMenux (#188) el servidor inyecta la ruta base en
// window.__EASYZFS_BASE__ (p.ej. "/plugins/easyzfs/"). Módulo sin dependencias
// para que tanto http.ts como events.ts lo importen sin ciclos.
export function basePath(): string {
  if (typeof window === 'undefined') return '/';
  const b = window.__EASYZFS_BASE__;
  return b && b.length > 1 ? b : '/';
}

export function apiBase(): string {
  return basePath() + 'api';
}
