import vue from '@vitejs/plugin-vue'
import { defineConfig } from 'vite'

export default defineConfig({
  plugins: [vue()],
  publicDir: '../../packages/ui/public',
  server: {
    proxy: { '/admin': 'http://127.0.0.1:8300' },
  },
})
