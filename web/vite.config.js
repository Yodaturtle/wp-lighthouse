import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';

// The build output is embedded into the Go binary.
export default defineConfig({
  plugins: [svelte()],
  build: {
    outDir: '../internal/webui/dist',
    emptyOutDir: true,
    assetsInlineLimit: 0
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8090',
      '/auth': 'http://127.0.0.1:8090'
    }
  }
});
