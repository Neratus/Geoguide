import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

export default defineConfig({
  plugins: [react()],
  server: {
    host: '0.0.0.0',
    proxy: {
      '/api': {
        target: 'http://host.docker.internal:80',
        changeOrigin: true,
      },
      '/media': {
        target: 'http://host.docker.internal:80',
        changeOrigin: true,
      },
    },
  },
})
