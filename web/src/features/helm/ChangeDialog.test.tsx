import { act, screen, waitFor, within } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { calls, detail, plan, renderHelm, resetHelm } from '@/test/helm'
import type { MemoryHandlers } from '@/transport/memory'
import { useHelm, type HelmRequest } from './helmStore'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

beforeEach(resetHelm)

const failure = (code: string, message: string) => async () => {
  throw JSON.stringify({ code, message })
}

async function open(request: HelmRequest, over: MemoryHandlers = {}) {
  const r = await renderHelm('releases', over)
  act(() => useHelm.getState().open(request))
  const dialog = await screen.findByRole('dialog')
  const q = within(dialog)
  return {
    ...r,
    dialog,
    q,
    preview: () => r.user.click(q.getByRole('button', { name: 'Preview' })),
    input: (name: string) => q.getByRole('textbox', { name }),
  }
}

const upgrade: HelmRequest = { kind: 'upgrade', release: { cluster: 'c1', namespace: 'team-a', name: 'web' } }
const install = (cluster = 'c1'): HelmRequest => ({ kind: 'install', cluster, chart: 'local/site', version: '', values: '' })
const CHART = 'Chart (repo/name or oci://…)'

async function openUpgrade(over: MemoryHandlers = {}) {
  const r = await open(upgrade, over)
  await waitFor(() => expect(r.q.getByRole('button', { name: 'Preview' })).toBeEnabled())
  return r
}

const upgradeRequest = {
  cluster: 'c1',
  namespace: 'team-a',
  release: 'web',
  chart: 'local/site',
  version: '',
  values: 'replicas: 2\n',
  wait: false,
  timeoutSeconds: 0,
  rollbackOnFailure: false,
  reuseValues: false,
  resetValues: true,
  confirm: '',
  chartDigest: '',
  revision: 0,
  revisionDeployed: '',
}

describe('ChangeDialog', () => {
  it('installs exactly what was previewed, with the chosen options', async () => {
    const { user, t, dock, q, preview, input } = await open(install(''), {
      HelmInstallPreview: async () =>
        plan([], { revision: 0, revisionDeployed: '', changes: null, hooks: null, crds: ['sites.example.com'] }),
    })
    const previewButton = q.getByRole('button', { name: 'Preview' })
    expect(previewButton).toBeDisabled()
    await user.selectOptions(q.getByRole('combobox', { name: 'Cluster' }), 'c1')
    expect(previewButton).toBeDisabled()
    await user.type(input('Release name'), ' site ')
    await user.clear(input('Namespace'))
    expect(previewButton).toBeDisabled()
    await user.type(input('Namespace'), 'web-ns')
    await user.type(input('Version'), '1.3.0')
    await user.type(input('YAML editor'), 'a: 1')
    await user.click(q.getByRole('checkbox', { name: 'Wait until resources are ready' }))
    await user.click(q.getByRole('checkbox', { name: 'Roll back on failure' }))
    await user.click(q.getByRole('checkbox', { name: 'Create the namespace' }))
    expect(q.queryByRole('checkbox', { name: 'Merge over the current values' })).not.toBeInTheDocument()
    await preview()

    const region = await q.findByRole('region', { name: 'Preview' })
    expect(within(region).getByText('No differences in the rendered objects.')).toBeInTheDocument()
    expect(within(region).getByRole('list', { name: 'Custom resource definitions' })).toHaveTextContent('sites.example.com')
    expect(within(region).queryByRole('list', { name: 'Hooks' })).not.toBeInTheDocument()
    const request = {
      cluster: 'c1',
      namespace: 'web-ns',
      release: 'site',
      chart: 'local/site',
      version: '1.3.0',
      values: 'a: 1',
      wait: true,
      timeoutSeconds: 0,
      rollbackOnFailure: true,
      createNamespace: true,
      confirm: '',
      chartDigest: '',
      revision: 0,
      revisionDeployed: '',
    }
    expect(calls(t, 'HelmInstallPreview')).toEqual([['HelmInstallPreview', request]])

    await user.click(q.getByRole('button', { name: 'Install' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(calls(t, 'HelmInstall')).toEqual([['HelmInstall', { ...request, version: 'v1.3.0', chartDigest: 'sha256:abc' }]])
    expect(dock.getState().tabs.map((x) => x.title)).toEqual(['install site'])
  })

  it('sends the merge-over-current choice, and withdraws the preview when it changes', async () => {
    const { user, t, q, preview } = await openUpgrade()
    await preview()
    await q.findByRole('region', { name: 'Preview' })
    expect(calls(t, 'HelmUpgradePreview')).toEqual([['HelmUpgradePreview', upgradeRequest]])

    await user.click(q.getByRole('checkbox', { name: 'Merge over the current values' }))
    expect(q.queryByRole('region', { name: 'Preview' })).not.toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Upgrade' })).toBeDisabled()
    await preview()
    await q.findByRole('region', { name: 'Preview' })
    const merged = { ...upgradeRequest, reuseValues: true, resetValues: false }
    expect(calls(t, 'HelmUpgradePreview').at(-1)).toEqual(['HelmUpgradePreview', merged])
    await user.click(q.getByRole('button', { name: 'Upgrade' }))
    await waitFor(() =>
      expect(calls(t, 'HelmUpgrade')).toEqual([
        [
          'HelmUpgrade',
          { ...merged, version: 'v1.3.0', chartDigest: 'sha256:abc', revision: 2, revisionDeployed: '2026-01-02T03:04:05Z' },
        ],
      ]),
    )
  })

  it('shows why a preview failed and offers nothing to apply', async () => {
    let answer!: (reason: unknown) => void
    const { q, preview } = await openUpgrade({ HelmUpgradePreview: () => new Promise((_, reject) => (answer = reject)) })
    await preview()
    expect(q.getByRole('button', { name: 'Rendering…' })).toBeDisabled()
    await act(async () => answer(JSON.stringify({ code: 'invalid', message: 'template: line 3' })))
    expect(q.getByRole('alert')).toHaveTextContent('template: line 3')
    expect(q.queryByRole('region', { name: 'Preview' })).not.toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Upgrade' })).toBeDisabled()
    expect(q.getByRole('button', { name: 'Preview' })).toBeEnabled()
  })

  it('asks for a new preview after a conflict', async () => {
    const { user, dock, q, preview } = await openUpgrade({
      HelmUpgrade: failure('conflict', 'the release changed; preview again'),
    })
    await preview()
    await q.findByRole('region', { name: 'Preview' })
    await user.click(q.getByRole('button', { name: 'Upgrade' }))
    expect(await q.findByRole('alert')).toHaveTextContent('the release changed; preview again')
    expect(q.queryByRole('region', { name: 'Preview' })).not.toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Upgrade' })).toBeDisabled()
    expect(dock.getState().tabs).toEqual([])

    await preview()
    await q.findByRole('region', { name: 'Preview' })
    expect(q.queryByRole('alert')).not.toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Upgrade' })).toBeEnabled()
  })

  it('keeps the preview after any other apply failure', async () => {
    const { user, q, preview } = await openUpgrade({ HelmUpgrade: failure('forbidden', 'not allowed') })
    await preview()
    await q.findByRole('region', { name: 'Preview' })
    await user.click(q.getByRole('button', { name: 'Upgrade' }))
    expect(await q.findByRole('alert')).toHaveTextContent('not allowed')
    expect(q.getByRole('region', { name: 'Preview' })).toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Upgrade' })).toBeEnabled()
  })

  it('cannot be closed while applying', async () => {
    let finish!: (id: string) => void
    const { user, q, preview } = await openUpgrade({ HelmUpgrade: () => new Promise((resolve) => (finish = resolve)) })
    await preview()
    await q.findByRole('region', { name: 'Preview' })
    await user.click(q.getByRole('button', { name: 'Upgrade' }))
    expect(q.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    await user.keyboard('{Escape}')
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await act(async () => finish('session-1'))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('leaves the chart to the user when several repositories have it', async () => {
    const hit = { name: 'site', version: '1.3.0', appVersion: '', description: '' }
    const { user, t, q, input } = await open(upgrade, {
      HelmSearchCharts: async () => [
        { ...hit, repo: 'a' },
        { ...hit, repo: 'b' },
        { ...hit, repo: 'c', name: 'site-extra' },
      ],
    })
    await waitFor(() => expect(q.getByRole('textbox', { name: 'YAML editor' })).toHaveValue('replicas: 2\n'))
    const chart = q.getByRole('combobox', { name: CHART })
    expect(chart).toHaveValue('')
    expect(q.getByRole('button', { name: 'Preview' })).toBeDisabled()
    expect([...document.querySelectorAll('datalist option')].map((o) => o.getAttribute('value'))).toEqual(['a/site', 'b/site'])
    expect(calls(t, 'HelmSearchCharts')).toEqual([['HelmSearchCharts', detail.chart]])
    await user.type(chart, 'b/site')
    expect(q.getByRole('button', { name: 'Preview' })).toBeEnabled()
    expect(input('Version')).toHaveValue('')
    await user.click(q.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
  })

  it('shows why the current release cannot be loaded', async () => {
    const { q } = await open(upgrade, { HelmRelease: failure('notFound', 'release: not found') })
    expect(await q.findByRole('alert')).toHaveTextContent('release: not found')
    expect(q.queryByText('Loading values…')).not.toBeInTheDocument()
    expect(q.getByRole('button', { name: 'Preview' })).toBeDisabled()
  })
})
