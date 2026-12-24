import { defineConfig, devices } from '@playwright/test'

// End-to-end tests run against the real binary (../bin/marrow) with a
// throwaway data folder. Build it first: `make all`.
const port = Number(process.env.MARROW_E2E_PORT) || 7399
const baseURL = `http://127.0.0.1:${port}`
export const adminState = 'e2e/.auth/admin.json'

// Headless Chromium has no GPU, so WebGL2 is given a software renderer.
const webgl = ['--use-angle=swiftshader', '--enable-unsafe-swiftshader', '--ignore-gpu-blocklist', '--enable-webgl']
// The fallback project takes WebGL away altogether.
const noWebgl = ['--disable-gpu', '--disable-3d-apis', '--disable-webgl', '--disable-webgl2']

export default defineConfig({
  testDir: 'e2e',
  outputDir: 'test-results',
  fullyParallel: false,
  workers: 1,
  retries: process.env.CI ? 1 : 0,
  forbidOnly: !!process.env.CI,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  timeout: 45_000,
  use: { baseURL, trace: 'retain-on-failure', viewport: { width: 1360, height: 860 } },
  webServer: { command: `node e2e/server.mjs ${port}`, url: `${baseURL}/healthz`, reuseExistingServer: false, timeout: 30_000 },
  projects: [
    { name: 'setup', testMatch: /setup\.spec\.ts/, use: { ...devices['Desktop Chrome'], launchOptions: { args: webgl } } },
    { name: 'glass', testMatch: /(glass|pages|library|watch)\.spec\.ts/, dependencies: ['setup'], use: { ...devices['Desktop Chrome'], launchOptions: { args: webgl }, storageState: adminState } },
    { name: 'player', testMatch: /player\.spec\.ts/, dependencies: ['setup'], use: { ...devices['Desktop Chrome'], launchOptions: { args: noWebgl }, storageState: adminState } },
    { name: 'no-webgl', testMatch: /fallback\.spec\.ts/, dependencies: ['setup'], use: { ...devices['Desktop Chrome'], launchOptions: { args: noWebgl } } },
  ],
})
