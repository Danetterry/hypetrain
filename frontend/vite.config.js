import { defineConfig } from 'vite';
import { svelte } from '@sveltejs/vite-plugin-svelte';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [tailwindcss(), svelte()],
  // the Go binary embeds this directory
  build: { outDir: '../backend/web', emptyOutDir: true },
  server: { proxy: { '/api': 'http://localhost:8080' } },
});
