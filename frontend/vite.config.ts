import { defineConfig, loadEnv } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig(({ mode }) => {
  const env = loadEnv(mode, process.cwd(), '')
  return {
    plugins: [react(), tailwindcss()],
    server: env.HAKO_DEV_API_TARGET
      ? {
          proxy: { '/v1': { target: env.HAKO_DEV_API_TARGET, changeOrigin: true } },
        }
      : undefined,
  }
})
