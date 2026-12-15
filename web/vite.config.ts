import { defineConfig } from 'vite';
import react from '@vitejs/plugin-react';

// Configuración de Vite: plugin React y proxy de /api al backend Go en desarrollo
export default defineConfig({
  plugins: [react()],
  // base relativa: la SPA se sirve desde "/" en una instalación independiente
  // y desde una ruta base (p.ej. /plugins/easyzfs/) en modo integrado ProxMenux
  // (#188). Con base './' los assets se resuelven relativos a la página.
  base: './',
  server: {
    proxy: {
      '/api': {
        target: 'http://localhost:8080',
        changeOrigin: true,
      },
    },
  },
  build: {
    target: 'es2022',
    chunkSizeWarningLimit: 320,
  },
});
