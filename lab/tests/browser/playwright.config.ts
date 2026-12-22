import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './specs',
  // One admin account, one TOTP step at a time: the files run one after another, in name order.
  workers: 1,
  fullyParallel: false,
  forbidOnly: true,
  retries: 0,
  timeout: 90_000,
  expect: { timeout: 15_000 },
  outputDir: './results/artifacts',
  reporter: [['list'], ['html', { open: 'never', outputFolder: './results/report' }]],
  use: {
    baseURL: process.env.PANEL_URL ?? 'https://server:7780',
    ignoreHTTPSErrors: true, // the panel of the lab has a self-signed certificate
    trace: 'retain-on-failure', // traces hold the lab's throwaway passwords
    screenshot: 'only-on-failure',
  },
})
