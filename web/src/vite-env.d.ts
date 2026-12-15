/// <reference types="vite/client" />

// Ruta base inyectada por el servidor en modo integrado ProxMenux (#188):
// window.__EASYZFS_BASE__ = "/plugins/easyzfs/". Ausente = "/".
interface Window {
  __EASYZFS_BASE__?: string;
}
