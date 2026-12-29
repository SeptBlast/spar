import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Suspense } from 'react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { FIRST_PANE, usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import type { HelmPlan, HelmRelease, HelmReleaseDetail, HelmUpgradeRequest } from '@/transport/types'
import HelmActionHost from './HelmActionHost'
import { useHelm } from './helmStore'
import ReleasesView from './ReleasesView'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const release: HelmRelease = {
  namespace: 'team-a',
  name: 'web',
  revision: 2,
  status: 'deployed',
  chart: 'site',
  chartVersion: '1.2.0',
  appVersion: '3.0',
  updated: '2026-01-02T03:04:05Z',
}
const detail: HelmReleaseDetail = {
  ...release,
  description: 'Upgrade complete',
  notes: 'Enjoy.',
  values: 'replicas: 2\n',
  computedValues: 'replicas: 2\nimage: x\n',
  manifest: 'kind: Deployment\n',
}
const plan = (risks: string[]): HelmPlan => ({
  chart: 'site',
  chartVersion: '1.3.0',
  version: 'v1.3.0',
  chartDigest: 'sha256:abc',
  revision: 2,
  revisionDeployed: '2026-01-02T03:04:05Z',
  current: '',
  new: '',
  changes: [
    { apiVersion: 'apps/v1', kind: 'Deployment', namespace: 'team-a', name: 'web', change: 'changed', current: 'replicas: 2', new: 'replicas: 0' },
  ],
  risks,
  hooks: [{ kind: 'Job', name: 'migrate', events: ['pre-upgrade'] }],
  crds: [],
})

const handlers = (over: MemoryHandlers = {}): MemoryHandlers => ({
  HelmReleases: async () => [release],
  HelmRelease: async () => detail,
  HelmSearchCharts: async () => [{ repo: 'local', name: 'site', version: '1.3.0', appVersion: '3.1', description: '' }],
  HelmUpgradePreview: async () => plan([]),
  HelmUpgrade: async () => 'session-1',
  HelmRollback: async () => 'session-2',
  ...over,
})

function Harness() {
  const request = useHelm((s) => !!s.request)
  return (
    <Suspense>
      <ReleasesView paneId={FIRST_PANE} />
      {request && <HelmActionHost />}
    </Suspense>
  )
}

async function render(over: MemoryHandlers = {}, tags = { production: false, readOnly: false }) {
  const user = userEvent.setup()
  const r = await renderWithSpar(<Harness />, {
    ListClusters: async () => [clusterInfo('c1', { tags })],
    ...handlers(over),
  })
  return { ...r, user }
}

const calls = (t: { calls: unknown[][] }, method: string) => t.calls.filter((c) => c[0] === method)

beforeEach(() => useHelm.setState({ selected: {}, request: null, version: 0 }))

describe('Helm releases', () => {
  it('lists releases of all namespaces and loads again on Refresh', async () => {
    const { user, t } = await render()
    const table = await screen.findByRole('table', { name: 'Helm releases' })
    const row = (await within(table).findByRole('button', { name: 'web' })).closest('tr')!
    for (const text of ['team-a', 'deployed', 'site 1.2.0', '3.0', '2']) expect(within(row).getByText(text)).toBeInTheDocument()
    expect(calls(t, 'HelmReleases')).toEqual([['HelmReleases', 'c1', '']])
    await user.type(screen.getByRole('textbox', { name: 'Release namespace' }), 'team-a')
    await user.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(calls(t, 'HelmReleases').at(-1)).toEqual(['HelmReleases', 'c1', 'team-a']))
  })

  it('previews an upgrade, then applies the previewed version and refreshes when it ends', async () => {
    const { user, t, dock } = await render()
    await user.click(await screen.findByRole('button', { name: 'web' }))
    await user.click(await screen.findByRole('button', { name: 'Upgrade…' }))
    const dialog = await screen.findByRole('dialog')
    const apply = () => within(dialog).getByRole('button', { name: 'Upgrade' })
    await waitFor(() => expect(within(dialog).getByRole('textbox', { name: 'YAML editor' })).toHaveValue('replicas: 2\n'))
    expect(within(dialog).getByRole('combobox', { name: 'Chart (repo/name or oci://…)' })).toHaveValue('local/site')
    expect(apply()).toBeDisabled()

    await user.click(within(dialog).getByRole('button', { name: 'Preview' }))
    expect(await within(dialog).findByRole('group', { name: 'Diff of Deployment web' })).toHaveTextContent('replicas: 0')
    expect(calls(t, 'HelmUpgrade')).toHaveLength(0)
    expect(within(dialog).getByRole('list', { name: 'Hooks' })).toHaveTextContent('Job migrate (pre-upgrade)')

    // Editing after the preview withdraws it.
    await user.type(within(dialog).getByRole('textbox', { name: 'YAML editor' }), 'x: 1')
    expect(apply()).toBeDisabled()
    await user.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await waitFor(() => expect(apply()).toBeEnabled())
    await user.click(apply())

    await waitFor(() => expect(calls(t, 'HelmUpgrade')).toHaveLength(1))
    const req = calls(t, 'HelmUpgrade')[0][1] as HelmUpgradeRequest
    expect(req).toMatchObject({
      release: 'web',
      chart: 'local/site',
      version: 'v1.3.0',
      chartDigest: 'sha256:abc',
      revision: 2,
      revisionDeployed: '2026-01-02T03:04:05Z',
      resetValues: true,
      reuseValues: false,
      confirm: '',
    })
    expect(dock.getState().tabs.map((x) => [x.kind, x.title])).toEqual([['helm', 'upgrade web']])

    const before = calls(t, 'HelmRelease').length
    act(() => t.emit({ type: 'session-closed', sessionId: 'session-1' }))
    await waitFor(() => expect(calls(t, 'HelmRelease').length).toBeGreaterThan(before))
  })

  it('asks for the release name on production when the preview has risks', async () => {
    const { user, t } = await render(
      { HelmUpgradePreview: async () => plan(['Deployment team-a/web is scaled to zero']) },
      { production: true, readOnly: false },
    )
    await user.click(await screen.findByRole('button', { name: 'web' }))
    await user.click(await screen.findByRole('button', { name: 'Upgrade…' }))
    const dialog = await screen.findByRole('dialog')
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Preview' })).toBeEnabled())
    await user.click(within(dialog).getByRole('button', { name: 'Preview' }))
    expect(await within(dialog).findByText('Deployment team-a/web is scaled to zero')).toBeInTheDocument()
    const apply = within(dialog).getByRole('button', { name: 'Upgrade' })
    expect(apply).toBeDisabled()
    await user.type(within(dialog).getByRole('textbox', { name: 'Type web to confirm' }), 'web')
    await user.click(apply)
    await waitFor(() => expect(calls(t, 'HelmUpgrade')).toHaveLength(1))
    expect(calls(t, 'HelmUpgrade')[0][1]).toMatchObject({ confirm: 'web' })
  })

  it('always asks for the release name to roll back on production', async () => {
    const { user, t } = await render(
      { HelmHistory: async () => [{ ...release, description: '' }, { ...release, revision: 1, description: '' }] },
      { production: true, readOnly: false },
    )
    await user.click(await screen.findByRole('button', { name: 'web' }))
    await user.click(await screen.findByRole('tab', { name: 'History' }))
    await user.click(await screen.findByRole('button', { name: 'Roll back to revision 1' }))
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Roll back' })
    expect(confirm).toBeDisabled()
    await user.type(within(dialog).getByRole('textbox', { name: 'Type web to confirm' }), 'web')
    await user.click(confirm)
    await waitFor(() => expect(calls(t, 'HelmRollback')).toEqual([['HelmRollback', 'c1', 'team-a', 'web', 1, { confirm: 'web' }]]))
  })

  it('shows what a stopped action really did, once it has ended', async () => {
    const { t, dock } = await render({ CloseSession: async () => {} })
    const tab = () => dock.getState().tabs[0]
    let id = ''
    act(() => {
      id = dock.getState().openHelm({ cluster: 'c1', namespace: 'team-a', name: 'web' }, 'session-9', 'upgrade web')
    })
    act(() => dock.getState().cancelSession(id))
    expect(calls(t, 'CloseSession')).toEqual([['CloseSession', 'session-9']])
    expect(tab()).toMatchObject({ status: 'live', cancelled: true })
    expect(useHelm.getState().version).toBe(0)

    act(() =>
      t.emit({ type: 'session-closed', sessionId: 'session-9', error: { code: 'conflict', message: 'cancelled; rolled back to revision 1' } }),
    )
    expect(tab()).toMatchObject({ status: 'ended', error: { message: 'cancelled; rolled back to revision 1' } })
    expect(useHelm.getState().version).toBe(1)

    // Closing a running tab refreshes too, when the action has ended.
    let second = ''
    act(() => {
      second = dock.getState().openHelm({ cluster: 'c1', namespace: 'team-a', name: 'web' }, 'session-10', 'uninstall web')
    })
    act(() => dock.getState().close(second))
    expect(useHelm.getState().version).toBe(1)
    act(() => t.emit({ type: 'session-closed', sessionId: 'session-10' }))
    expect(useHelm.getState().version).toBe(2)
  })

  it('disables mutations with a reason on a read-only cluster', async () => {
    const { user } = await render(
      { HelmHistory: async () => [{ ...release, description: '' }, { ...release, revision: 1, description: '' }] },
      { production: false, readOnly: true },
    )
    await user.click(await screen.findByRole('button', { name: 'web' }))
    for (const name of ['Upgrade…', 'Uninstall…']) {
      const button = await screen.findByRole('button', { name })
      expect(button).toBeDisabled()
      expect(button.parentElement).toHaveAttribute('title', 'Cluster is read-only')
    }
    await user.click(screen.getByRole('tab', { name: 'History' }))
    expect(await screen.findByRole('button', { name: 'Roll back to revision 1' })).toBeDisabled()
    expect(usePanes.getState().panes).toHaveLength(1)
  })
})
