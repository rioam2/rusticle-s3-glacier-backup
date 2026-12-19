import preact from '@preact/preset-vite'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [preact()],
  server: { proxy: { '/api': 'http://localhost:8080' } },
  build: {
    outDir: '../internal/service/web/dist',
    emptyOutDir: true,
    assetsInlineLimit: 0, // the service's content security policy blocks data: addresses
    rollupOptions: { input: ['index.html', 'components.html'] },
  },
})
