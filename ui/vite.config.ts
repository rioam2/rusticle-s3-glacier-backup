import preact from '@preact/preset-vite'
import tailwindcss from '@tailwindcss/vite'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [preact(), tailwindcss()],
  server: { proxy: { '/api': 'http://localhost:8080' } },
  build: {
    outDir: '../internal/service/web/dist',
    emptyOutDir: true,
    assetsInlineLimit: 0, // the service's content security policy blocks data: addresses
    license: true, // scripts/licenses.sh needs it
    rollupOptions: { input: ['index.html', 'components.html'] },
  },
})
