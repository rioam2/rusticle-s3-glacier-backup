import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: 'tests',
  globalSetup: './tests/build.ts',
  forbidOnly: !!process.env.CI,
  expect: { timeout: 15_000 }, // a live update can take 5 seconds, which is also Playwright's default
  use: { channel: 'chrome', trace: 'retain-on-failure' },
})
