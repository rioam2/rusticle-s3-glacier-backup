import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: 'tests',
  globalSetup: './tests/build.ts',
  forbidOnly: !!process.env.CI,
  use: { channel: 'chrome', trace: 'retain-on-failure' },
})
