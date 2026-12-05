import { execFileSync } from 'node:child_process'
import { expect, test } from '@playwright/test'

// Runs against `wails dev` (playwright.config.ts) over the kind cluster from
// test/e2e/kind.yaml. The cluster is the app's only kubeconfig source.
const CONTEXT = `kind-${process.env.SPAR_E2E_KIND ?? 'spar-e2e'}`
const POD = 'spar-smoke'

// Synchronous calls block Playwright's own timers, so each one has a hard timeout.
const kubectl = (...args: string[]) =>
  execFileSync('kubectl', ['--context', CONTEXT, ...args], { encoding: 'utf8', timeout: 90_000 })

test.beforeAll(() => {
  test.setTimeout(120_000)
  kubectl('delete', 'pod', POD, '-n', 'default', '--ignore-not-found', '--force', '--grace-period=0')
  kubectl(
    'run',
    POD,
    '-n',
    'default',
    '--image=busybox:1.36',
    '--restart=Never',
    '--',
    'sh',
    '-c',
    'i=0; while true; do i=$((i+1)); echo "smoke-$i"; sleep 1; done',
  )
  kubectl('wait', '--for=condition=Ready', `pod/${POD}`, '-n', 'default', '--timeout=75s')
})

test.afterAll(() => {
  kubectl('delete', 'pod', POD, '-n', 'default', '--ignore-not-found', '--grace-period=0', '--wait=false')
})

test('connect, list pods, open details and logs, palette navigation', async ({ page }) => {
  await page.goto('/')
  const mod = process.platform === 'darwin' ? 'Meta' : 'Control'
  // ⌘K, pick a resource type by its kind.
  const goTo = async (kind: string) => {
    await page.keyboard.press(`${mod}+k`)
    const palette = page.getByRole('dialog', { name: 'Command palette' })
    await palette.getByRole('combobox').fill(kind)
    await palette.getByRole('option', { name: new RegExp(`^${kind}\\b`) }).first().click()
    await expect(palette).toBeHidden()
  }

  // The cluster appears in the catalog and becomes ready on click.
  const cluster = page.getByRole('treeitem', { name: new RegExp(`^${CONTEXT} \\(`) })
  await expect(cluster).toBeVisible()
  await cluster.click()
  await expect(cluster).toHaveAttribute('aria-label', /Ready/)

  // ⌘K → Pod navigates; Pods lists the busybox pod.
  await goTo('Pod')
  const row = page.getByTestId('resource-row').filter({ hasText: POD })
  await expect(row).toBeVisible()

  // Opening it shows Overview, YAML and Events.
  await row.click()
  const details = page.getByRole('complementary', { name: 'Details' })
  for (const tab of ['Overview', 'YAML', 'Events']) await expect(details.getByRole('tab', { name: tab })).toBeVisible()
  await details.getByRole('tab', { name: 'YAML' }).click()
  await expect(details.getByText(`name: ${POD}`).first()).toBeVisible()

  // Logs opens the dock and streams lines.
  await details.getByRole('button', { name: 'Logs', exact: true }).click()
  await expect(page.getByTestId('log-line').filter({ hasText: /^smoke-\d+$/ }).first()).toBeVisible()

  // Away to Nodes and back to Pods through the palette.
  await goTo('Node')
  await expect(page.getByTestId('resource-row').filter({ hasText: 'spar-e2e-control-plane' })).toBeVisible()
  await goTo('Pod')
  await expect(page.getByTestId('resource-row').filter({ hasText: POD })).toBeVisible()
})
