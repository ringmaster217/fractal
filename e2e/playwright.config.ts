import { defineConfig } from '@playwright/test';

// The browser must decode H.264 and AAC, which Playwright's own Chromium does
// not: Google Chrome, or a Chromium named by FRACTAL_E2E_BROWSER.
const executablePath = process.env.FRACTAL_E2E_BROWSER;

export default defineConfig({
  testDir: 'tests',
  workers: 1,
  retries: 0,
  forbidOnly: !!process.env.CI,
  timeout: 120_000,
  expect: { timeout: 20_000 },
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    channel: executablePath ? undefined : (process.env.FRACTAL_E2E_CHANNEL ?? 'chrome'),
    launchOptions: { executablePath, args: ['--autoplay-policy=no-user-gesture-required'] },
    viewport: { width: 1400, height: 900 },
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
});
