import { defineConfig, devices } from '@playwright/test'

/**
 * 生产库副本演练的配置：不启停服务（服务由人手动起在 E2E_BASE_URL），
 * 只跑 prod-self-improve.spec.ts。生产库很大，串行执行。
 */
export default defineConfig({
  testDir: './specs',
  testMatch: 'prod-self-improve.spec.ts',
  fullyParallel: false,
  workers: 1,
  timeout: 90000,
  expect: { timeout: 20000 },
  reporter: [['list']],
  use: {
    baseURL: process.env.E2E_BASE_URL || 'http://127.0.0.1:20556',
    serviceWorkers: 'block',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  projects: [{ name: 'chromium-prod', use: { ...devices['Desktop Chrome'] } }],
})
