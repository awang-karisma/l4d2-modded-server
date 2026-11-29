import { defineConfig } from 'vite';
import solid from 'vite-plugin-solid';

export default defineConfig({
  plugins: [solid()],
  build: { outDir: '../web/dist', emptyOutDir: true },
  server: {
    proxy: { '/api': 'http://127.0.0.1:8080' },
  },
});
