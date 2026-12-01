import { defineConfig, devices } from '@playwright/test';

// Measurements, not gates (e2e/visual/chat-image-scroll.measure.ts): run by
// e2e/visual/run-measure.sh against the production build in dist/, in the
// pinned Playwright image. Neither playwright.config.ts nor
// playwright.visual.config.ts collects `*.measure.ts`.
const port = Number(process.env.VISUAL_PORT || 4392);

export default defineConfig({
  testDir: './e2e/visual',
  testMatch: '**/*.measure.ts',
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: 'test-results-measure',
  timeout: 300_000,
  expect: { timeout: 20_000 },
  use: {
    baseURL: process.env.BASE_URL || `http://127.0.0.1:${port}`,
    ...devices['Desktop Chrome'],
    locale: 'en-US',
    timezoneId: 'UTC',
    reducedMotion: 'reduce',
    deviceScaleFactor: 1,
    viewport: { width: 1440, height: 900 },
    colorScheme: 'dark',
  },
  ...(process.env.BASE_URL
    ? {}
    : {
        webServer: {
          command: `npx vite preview --host 127.0.0.1 --port ${port} --strictPort`,
          url: `http://127.0.0.1:${port}`,
          reuseExistingServer: false,
          timeout: 120_000,
        },
      }),
});
