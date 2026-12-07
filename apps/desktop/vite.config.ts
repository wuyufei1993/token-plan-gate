import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [vue()],
  base: './',
  publicDir: '../../packages/ui/public',
  build: {
    rollupOptions: {
      input: ['index.html', 'tray-summary.html'],
    },
  },
})
