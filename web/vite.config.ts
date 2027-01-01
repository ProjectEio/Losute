import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
export default defineConfig({
  resolve: { alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) } },
  build: { outDir: 'build/ui', emptyOutDir: true },
  server: { host: '127.0.0.1', proxy: { '/api': { target: 'http://127.0.0.1:8787', changeOrigin: true } } },
  esbuild: { jsx: 'automatic' },
})
