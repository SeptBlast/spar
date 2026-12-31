import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import type { MetricsSource, MetricsSourceStatus, Settings } from '@/transport/types'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: [],
  cloudKubeconfigs: false,
  cloudKubeconfigDir: '/home/u/.spar/kubeconfigs',
  clusters: {},
  hotbar: [],
  informerGraceSeconds: 60,
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
}

const status = (over: Partial<MetricsSourceStatus>): MetricsSourceStatus => ({
  mode: 'none',
  origin: 'detected',
  endpoint: '',
  tenant: false,
  secretSet: false,
  dcgm: false,
  ...over,
})

const withSource = (metrics: MetricsSource): Settings => ({
  ...SETTINGS,
  clusters: { c1: { production: false, readOnly: false, metrics } },
})

async function openMetrics(handlers: MemoryHandlers) {
  await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
    GetSettings: async () => SETTINGS,
    MetricsSource: async () => status({ problem: 'No Prometheus found' }),
    ...handlers,
  })
  const dialog = await screen.findByRole('dialog', { name: 'Settings' })
  await userEvent.click(await within(dialog).findByRole('tab', { name: 'Metrics' }))
  return within(dialog)
}

describe('Settings → Metrics', () => {
  it('shows the resolved status and fills a chosen candidate', async () => {
    const tested: unknown[][] = []
    const saved: Settings[] = []
    const d = await openMetrics({
      MetricsSource: async () =>
        status({ problem: 'Several Prometheus services found; choose one in Settings', candidates: ['monitoring/prom:web'] }),
      TestMetricsSource: async (...args) => {
        tested.push(args)
        return status({ mode: 'service', origin: 'configured', endpoint: 'monitoring/prom:web' })
      },
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    expect(await d.findByText(/Several Prometheus services found/)).toBeInTheDocument()

    await userEvent.click(d.getByRole('button', { name: 'Use monitoring/prom:web' }))
    expect(d.getByRole('radio', { name: 'Service' })).toBeChecked()
    expect(d.getByRole('textbox', { name: 'Namespace' })).toHaveValue('monitoring')
    expect(d.getByRole('textbox', { name: 'Service' })).toHaveValue('prom')
    expect(d.getByRole('textbox', { name: 'Port' })).toHaveValue('web')
    // The API server consumes Authorization on the proxy path.
    expect(d.queryByRole('combobox', { name: 'Authentication' })).not.toBeInTheDocument()

    await userEvent.type(d.getByRole('textbox', { name: 'Tenant' }), 't1')
    await userEvent.click(d.getByRole('button', { name: 'Test' }))
    const src = { mode: 'service', namespace: 'monitoring', service: 'prom', port: 'web', tenant: 't1' }
    expect(await d.findByText(/Connected: monitoring\/prom:web/)).toBeInTheDocument()
    expect(tested).toEqual([['c1', src, '']])

    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters.c1.metrics).toEqual(src)
  })

  it('keeps the secret write-only and stores it after the source is saved', async () => {
    const calls: unknown[][] = []
    let stored = SETTINGS
    const d = await openMetrics({
      GetSettings: async () => stored,
      SaveSettings: async (s) => {
        stored = s
        calls.push(['SaveSettings', s])
      },
      SetMetricsSecret: async (...args) => {
        calls.push(['SetMetricsSecret', ...args])
      },
      TestMetricsSource: async (...args) => {
        calls.push(['TestMetricsSource', ...args])
        return status({ mode: 'url', endpoint: 'prom.example', problem: 'Prometheus rejected the credentials' })
      },
    })
    await userEvent.click(d.getByRole('radio', { name: 'Direct URL' }))
    await userEvent.type(d.getByRole('textbox', { name: 'URL' }), 'https://prom.example')
    await userEvent.selectOptions(d.getByRole('combobox', { name: 'Authentication' }), 'bearer')
    const secret = d.getByLabelText('Token')
    expect(secret).toHaveAttribute('type', 'password')
    expect(secret).toHaveValue('')
    await userEvent.type(secret, 'tok')

    const src = { mode: 'url', url: 'https://prom.example', auth: 'bearer' }
    await userEvent.click(d.getByRole('button', { name: 'Test' }))
    expect(await d.findByText(/Prometheus rejected the credentials/)).toBeInTheDocument()
    expect(calls).toEqual([['TestMetricsSource', 'c1', src, 'tok']])

    calls.length = 0
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(calls).toHaveLength(2))
    expect(calls.map((c) => c[0])).toEqual(['SaveSettings', 'SetMetricsSecret'])
    expect(calls[1]).toEqual(['SetMetricsSecret', 'c1', 'tok'])
    expect(JSON.stringify(calls[0])).not.toContain('tok"')
  })

  it('shows a saved secret and removes it', async () => {
    let saved = true
    const d = await openMetrics({
      GetSettings: async () => withSource({ mode: 'url', url: 'https://prom.example', auth: 'basic', username: 'u' }),
      MetricsSource: async () => status({ mode: 'url', endpoint: 'prom.example', secretSet: saved }),
      SetMetricsSecret: async (_, v) => {
        saved = v !== ''
      },
    })
    expect(await d.findByText('Saved')).toBeInTheDocument()
    await userEvent.click(d.getByRole('button', { name: 'Remove saved password' }))
    expect(await d.findByText('Not set')).toBeInTheDocument()
    expect(saved).toBe(false)
  })

  it('describes a direct URL of an unconnected cluster without claiming a connection', async () => {
    const d = await openMetrics({
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      GetSettings: async () => withSource({ mode: 'url', url: 'https://prom.example' }),
      MetricsSource: async () => status({ mode: 'url', origin: 'configured', endpoint: 'prom.example' }),
    })
    expect(await d.findByText('prom.example (configured): not tested')).toBeInTheDocument()
  })

  it('drops the shown status when a field is edited', async () => {
    const d = await openMetrics({
      GetSettings: async () => withSource({ mode: 'url', url: 'https://prom.example', auth: 'bearer' }),
      MetricsSource: async () => status({ mode: 'url', endpoint: 'prom.example', secretSet: true }),
    })
    expect(await d.findByText(/Connected: prom\.example/)).toBeInTheDocument()
    expect(d.getByText('Saved')).toBeInTheDocument()
    await userEvent.type(d.getByRole('textbox', { name: 'URL' }), 'x')
    expect(d.queryByText(/Connected:/)).not.toBeInTheDocument()
    expect(d.queryByText('Saved')).not.toBeInTheDocument()
  })

  it('ignores the initial status once Test has started', async () => {
    let reply: (s: MetricsSourceStatus) => void = () => {}
    const d = await openMetrics({
      MetricsSource: () => new Promise((r) => (reply = r)),
      TestMetricsSource: async () => status({ mode: 'service', endpoint: 'tested/prom:web' }),
    })
    await userEvent.click(d.getByRole('button', { name: 'Test' }))
    expect(await d.findByText(/tested\/prom:web/)).toBeInTheDocument()
    await act(async () => reply(status({ mode: 'service', endpoint: 'stale/prom:web' })))
    expect(d.queryByText(/stale/)).not.toBeInTheDocument()
    expect(d.getByText(/tested\/prom:web/)).toBeInTheDocument()
  })

  it('keeps a mode it does not know and says so', async () => {
    const saved: Settings[] = []
    const metrics = { mode: 'thanos', url: 'https://prom.example' } as unknown as MetricsSource
    const d = await openMetrics({
      GetSettings: async () => withSource(metrics),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    expect(d.getByRole('alert')).toHaveTextContent('Unknown source mode “thanos”')
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters.c1.metrics).toEqual(metrics)
  })

  it('does not ask a cluster that is not connected', async () => {
    const status_ = vi.fn(async () => status({}))
    const d = await openMetrics({
      ListClusters: async () => [clusterInfo('c2', { state: 'disconnected' })],
      MetricsSource: status_,
    })
    expect(d.getByText('Connect the cluster to see or test its source.')).toBeInTheDocument()
    expect(d.getByRole('button', { name: 'Test' })).toBeDisabled()
    expect(status_).not.toHaveBeenCalled()
  })
})

/**
 * Two files each with a context `dev`: the second is `dev@b` until the first is
 * renamed to `staging`, when it takes over the ID `dev`.
 */
describe('Settings → Metrics when cluster IDs move', () => {
  const source = (host: string): MetricsSource => ({ mode: 'url', url: `https://${host}.example`, auth: 'bearer' })
  const tags = (host: string) => ({ production: false, readOnly: false, metrics: source(host) })

  async function open(both: boolean) {
    // moved and savedURL stand for what changes behind the dialog's back.
    const world = { moved: false, savedURL: '' }
    const calls: unknown[][] = []
    let closed = false
    let sources: string[] = []
    let saved: Settings['clusters'] | undefined
    const info = (id: string, file: string, name: string) => clusterInfo(id, { file, name })
    await renderWithSpar(<SettingsDialog open initialFile="/a" onOpenChange={(o) => (closed = !o)} />, {
      ListClusters: async () =>
        world.moved
          ? [info('staging', '/a', 'staging'), ...(both ? [info('dev', '/b', 'dev')] : [])]
          : [info('dev', '/a', 'dev'), ...(both ? [info('dev@b', '/b', 'dev')] : [])],
      GetSettings: async () => {
        const clusters: Settings['clusters'] = world.moved
          ? { staging: tags('a'), ...(both && { dev: tags('b') }) }
          : (saved ?? { dev: tags('a'), ...(both && { 'dev@b': tags('b') }) })
        if (world.savedURL) clusters.dev = { ...clusters.dev, metrics: { ...source('a'), url: world.savedURL } }
        return { ...SETTINGS, kubeconfigSources: sources, clusters }
      },
      MetricsSource: async () => status({ mode: 'url' }),
      ListKubeconfigFiles: async () => ['/a'],
      ReadKubeconfig: async () =>
        `contexts:\n- name: ${world.moved ? 'staging' : 'dev'}\n  context:\n    cluster: k\n`,
      RenameContext: async () => {
        world.moved = true
      },
      SaveSettings: async (s) => {
        // A changed source list reloads the kubeconfigs, moving the IDs too.
        if (s.kubeconfigSources.join() !== sources.join()) world.moved = true
        sources = s.kubeconfigSources
        saved = s.clusters
        calls.push(['SaveSettings'])
      },
      SetMetricsSecret: async (...args) => {
        calls.push(['SetMetricsSecret', ...args])
      },
    })
    const dialog = within(await screen.findByRole('dialog', { name: 'Settings' }))
    const tab = (name: string) => userEvent.click(dialog.getByRole('tab', { name }))
    const save = () => userEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await dialog.findByRole('button', { name: 'Rename dev' })
    await tab('Metrics')
    await userEvent.type(dialog.getByLabelText('Token'), 'token-of-a')
    return { dialog, tab, save, calls, world, closed: () => closed }
  }

  const notice = 'Contexts changed: enter the password or token again.'

  it.each([
    ['whose ID is gone', false],
    ['whose ID now names another cluster', true],
  ])('drops a typed secret %s after a rename', async (_, both) => {
    const { dialog, tab, save, calls } = await open(both)
    await tab('Kubeconfig files')
    await userEvent.click(dialog.getByRole('button', { name: 'Rename dev' }))
    await userEvent.type(dialog.getByRole('textbox', { name: 'New name for dev' }), '{selectall}staging{enter}')
    await dialog.findByRole('button', { name: 'Rename staging' })

    await tab('Metrics')
    expect(await dialog.findByText(notice)).toBeInTheDocument()
    expect(dialog.getByLabelText('Token')).toHaveValue('')
    await save()
    await waitFor(() => expect(calls).toContainEqual(['SaveSettings']))
    expect(calls.filter((c) => c[0] === 'SetMetricsSecret')).toEqual([])
  })

  it('stores the secret when nothing moved', async () => {
    const { save, calls, closed } = await open(true)
    await save()
    await waitFor(() => expect(closed()).toBe(true))
    expect(calls).toEqual([['SaveSettings'], ['SetMetricsSecret', 'dev', 'token-of-a']])
  })

  it.each([
    ['the kubeconfig was edited outside Spar', (w: { moved: boolean }) => (w.moved = true)],
    [
      'the saved URL has another origin',
      (w: { savedURL: string }) => (w.savedURL = 'https://elsewhere.example'),
    ],
  ])('does not store a secret when %s', async (_, change) => {
    const { dialog, save, calls, world, closed } = await open(true)
    change(world)
    await save()
    expect(await dialog.findByRole('alert')).toHaveTextContent('Settings saved. ' + notice)
    expect(calls).toEqual([['SaveSettings']])
    expect(closed()).toBe(false)
  })

  it('does not store a secret typed before its URL changed origin', async () => {
    const { dialog, save, calls } = await open(true)
    await userEvent.type(dialog.getByRole('textbox', { name: 'URL' }), '.other')
    await save()
    expect(await dialog.findByRole('alert')).toHaveTextContent(notice)
    expect(calls).toEqual([['SaveSettings']])
  })

  it('does not store a secret when the same Save changes the sources', async () => {
    const { dialog, tab, save, calls, closed } = await open(true)
    await tab('Kubeconfig sources')
    await userEvent.type(dialog.getByRole('textbox', { name: 'Kubeconfig sources' }), '/b')
    await save()
    expect(await dialog.findByRole('alert')).toHaveTextContent('Settings saved. ' + notice)
    expect(calls).toEqual([['SaveSettings']])
    expect(closed()).toBe(false)

    // Entered again, it is stored for the cluster now picked.
    await tab('Metrics')
    await userEvent.selectOptions(dialog.getByRole('combobox', { name: 'Metrics cluster' }), 'staging')
    await userEvent.type(dialog.getByLabelText('Token'), 'token-of-a')
    await save()
    await waitFor(() => expect(closed()).toBe(true))
    expect(calls.slice(1)).toEqual([['SaveSettings'], ['SetMetricsSecret', 'staging', 'token-of-a']])
  })
})
