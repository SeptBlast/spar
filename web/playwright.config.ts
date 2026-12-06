import { defineConfig, devices } from '@playwright/test'

// Smoke test of the real app (Go backend + UI) through `wails dev`, which
// serves the UI with live bindings at :34115. Needs the kind cluster from
// test/e2e/kind.yaml with test/e2e's busybox pod (see web/e2e/smoke.spec.ts).
export default defineConfig({
  testDir: './e2e',
  timeout: 120_000,
  expect: { timeout: 30_000 },
  retries: process.env.CI ? 1 : 0,
  // CI: 'list' prints progress live (github and html only report at the end).
  reporter: process.env.CI ? [['list'], ['github'], ['html', { open: 'never' }]] : 'list',
  use: { baseURL: 'http://localhost:34115', trace: 'retain-on-failure', ...devices['Desktop Chrome'] },
  webServer: {
    command: './e2e/dev-server.sh',
    url: 'http://localhost:34115',
    timeout: 300_000,
    // Never attach to a running `make dev`: it has the developer's real clusters.
    reuseExistingServer: false,
    stdout: 'pipe',
    // dev-server.sh stops wails dev and its children on SIGTERM.
    gracefulShutdown: { signal: 'SIGTERM', timeout: 10_000 },
  },
})
