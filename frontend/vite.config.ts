import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// 开发期把 /api 与 WebSocket 代理到本地 Go 后端（默认 :18080）
export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      '/api/v1/ssh/': { target: process.env.OPSHUB_BACKEND || 'http://127.0.0.1:18080', ws: true, changeOrigin: false },
      '/api': {
        target: process.env.OPSHUB_BACKEND || 'http://127.0.0.1:18080',
        changeOrigin: true,
        ws: true,
      },
    },
  },
  build: {
    outDir: 'dist',
    chunkSizeWarningLimit: 2000,
  },
})
