import { defineConfig } from 'vite';

// Vite serves the UI in dev (port 5173) and proxies API/WebSocket calls to the Node backend.
export default defineConfig({
  root: 'web',
  build: { outDir: '../dist', emptyOutDir: true },
  server: {
    host: '127.0.0.1',
    proxy: {
      '/api': 'http://127.0.0.1:8022',
      '/ws': { target: 'ws://127.0.0.1:8022', ws: true },
    },
  },
});
