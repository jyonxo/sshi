import { defineConfig } from 'vite';
import { UgosViteBuilder } from '@ugreen-nas/builder-open';

// UGREEN's Vite plugin wraps the build for UGOS Pro (window metadata, version.json).
const builder = new UgosViteBuilder({
  windowConfig: { width: 1100, height: 720, minWidth: 640, minHeight: 420 },
  getIgnoreFolder: (c) => c,
});

export default defineConfig({
  plugins: [...builder.pluginEntry()],
  // `npm run dev` outside UGOS: proxy /api to a backend started with NASSSH_DEV_NOAUTH=1.
  server: { host: '127.0.0.1', proxy: { '/api': 'http://127.0.0.1:21010' } },
});
