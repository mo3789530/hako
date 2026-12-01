import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './e2e',
  use: {
    baseURL: 'http://127.0.0.1:4173',
    launchOptions: process.env.HAKO_CHROMIUM_PATH
      ? { executablePath: process.env.HAKO_CHROMIUM_PATH }
      : {},
  },
  webServer: {
    command:
      'VITE_COGNITO_ISSUER=https://issuer.example.test VITE_COGNITO_CLIENT_ID=test-client bun run dev --host 127.0.0.1 --port 4173 --strictPort',
    url: 'http://127.0.0.1:4173',
    reuseExistingServer: false,
  },
})
