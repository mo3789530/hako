import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '')
  const apiTarget = process.env.HAKO_DEV_API_TARGET || env.HAKO_DEV_API_TARGET
  return {
    plugins: [react(), tailwindcss()],
    server: apiTarget
      ? {
          host: '127.0.0.1',
          proxy: { '/v1': { target: apiTarget, changeOrigin: true } },
        }
      : undefined,
  }
})
