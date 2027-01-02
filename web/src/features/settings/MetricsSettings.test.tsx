import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { boundTags, clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers } from '@/transport/memory'
import type { MetricsSource, MetricsSourceStatus, Settings } from '@/transport/types'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: [],
  cloudKubeconfigs: false,
  configPath: '~/.spar/config.yaml',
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
  clusters: { c1: boundTags(clusterInfo('c1'), { production: false, readOnly: false, metrics }) },
})

/** target is what SetMetricsSecret expects of the cluster clusterInfo(id). */
const target = (id: string, origin: string) => ({ file: clusterInfo(id).file, context: id, origin })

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
    expect(calls[1]).toEqual(['SetMetricsSecret', 'c1', 'tok', target('c1', 'https://prom.example')])
    expect(JSON.stringify(calls[0])).not.toContain('tok"')
  })

  // The browser rewrites these hosts and ports and Go does not: only the typed
  // URL normalises the same on both sides.
  it.each(['https://[2001:0db8:0:0:0:0:0:1]', 'https://10.1', 'https://h:', 'https://h:0443'])(
    'sends the URL %s as typed with its secret',
    async (url) => {
      const sent: unknown[] = []
      const d = await openMetrics({
        SaveSettings: async () => {},
        SetMetricsSecret: async (_, __, expected) => {
          sent.push(expected)
        },
      })
      await userEvent.click(d.getByRole('radio', { name: 'Direct URL' }))
      // user-event reads [ as the start of a key name.
      await userEvent.type(d.getByRole('textbox', { name: 'URL' }), url.replaceAll('[', '[['))
      await userEvent.selectOptions(d.getByRole('combobox', { name: 'Authentication' }), 'bearer')
      await userEvent.type(d.getByLabelText('Token'), 'tok')
      await userEvent.click(d.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(sent).toEqual([target('c1', url)]))
    },
  )

  // Types a token for one URL, retypes the URL, types more and saves.
  async function retype(first: string, second: string, refuse = false) {
    const sent: unknown[] = []
    const d = await openMetrics({
      SaveSettings: async () => {},
      SetMetricsSecret: async (_, value, expected) => {
        if (refuse) throw new SparError('conflict', 'The URL changed: enter the password or token again')
        sent.push([value, expected])
      },
    })
    await userEvent.click(d.getByRole('radio', { name: 'Direct URL' }))
    const url = d.getByRole('textbox', { name: 'URL' })
    await userEvent.type(url, first)
    await userEvent.selectOptions(d.getByRole('combobox', { name: 'Authentication' }), 'bearer')
    await userEvent.type(d.getByLabelText('Token'), 'to')
    await userEvent.clear(url)
    await userEvent.type(url, second)
    await userEvent.type(d.getByLabelText('Token'), 'k')
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    return { d, sent }
  }

  it.each([
    ['the host changed', 'https://a.example', false],
    ['the host changed from one only Go parses', 'https://host.1', false],
    // The same origin to a browser, not to Go.
    ['the backend refuses the spelling', 'https://b.example:0443', true],
  ])('says the URL changed when %s after typing', async (_, first, refuse) => {
    const { d, sent } = await retype(first, 'https://b.example', refuse)
    expect(await d.findByRole('alert')).toHaveTextContent('The URL changed')
    expect(sent).toEqual([])
  })

  it('binds a secret begun before the URL had an origin to the finished URL', async () => {
    const { sent } = await retype('https://', 'https://b.example')
    await waitFor(() => expect(sent).toEqual([['tok', target('c1', 'https://b.example')]]))
  })

  it('takes no typing in the secret field while Save runs', async () => {
    let finish = () => {}
    const d = await openMetrics({
      GetSettings: async () => withSource({ mode: 'url', url: 'https://prom.example', auth: 'bearer' }),
      SaveSettings: () =>
        new Promise<void>((_, reject) => {
          finish = () => reject(new SparError('invalid', 'refused'))
        }),
    })
    const secret = d.getByLabelText('Token')
    expect(secret).toBeEnabled()
    await userEvent.click(d.getByRole('button', { name: 'Save' }))
    expect(secret).toBeDisabled()
    await act(async () => finish())
    expect(secret).toBeEnabled()
  })

  it('shows a saved secret and removes it', async () => {
    let saved = true
    const d = await openMetrics({
      GetSettings: async () =>
        withSource({ mode: 'url', url: 'https://prom.example:0443/p', auth: 'basic', username: 'u' }),
      MetricsSource: async () => status({ mode: 'url', endpoint: 'prom.example', secretSet: saved }),
      SetMetricsSecret: async (_, v, expected) => {
        expect(expected).toEqual(target('c1', 'https://prom.example:0443/p'))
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
    // What the backend holds; moved stands for a change of the kubeconfig.
    const world = { moved: false, savedURL: '' }
    const calls: unknown[][] = []
    let closed = false
    let sources: string[] = []
    let saved: Settings['clusters'] | undefined
    const info = (id: string, file: string, name: string) => clusterInfo(id, { file, name })
    const list = () =>
      world.moved
        ? [info('staging', '/a', 'staging'), ...(both ? [info('dev', '/b', 'dev')] : [])]
        : [info('dev', '/a', 'dev'), ...(both ? [info('dev@b', '/b', 'dev')] : [])]
    const clusters = (): Settings['clusters'] => {
      const c: Settings['clusters'] = world.moved
        ? { staging: tags('a'), ...(both && { dev: tags('b') }) }
        : // A copy: like the real transport, never the object SaveSettings was given.
        { ...(saved ?? { dev: tags('a'), ...(both && { 'dev@b': tags('b') }) }) }
      if (world.savedURL) c.dev = { ...c.dev, metrics: { ...source('a'), url: world.savedURL } }
      return Object.fromEntries(
        Object.entries(c).map(([id, t]) => {
          const i = list().find((x) => x.id === id)
          return [id, i ? boundTags(i, t) : t]
        }),
      )
    }
    await renderWithSpar(<SettingsDialog open initialFile="/a" onOpenChange={(o) => (closed = !o)} />, {
      ListClusters: async () => list(),
      GetSettings: async () => ({ ...SETTINGS, kubeconfigSources: sources, clusters: clusters() }),
      MetricsSource: async () => status({ mode: 'url', secretSet: true }),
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
        // A copy, as over the bridge: savedURL must not change what the UI sent.
        saved = structuredClone(s.clusters)
        calls.push(['SaveSettings'])
      },
      SetMetricsSecret: async (id, secret, expected) => {
        const c = list().find((x) => x.id === id)
        const origin = new URL(clusters()[id].metrics!.url!).origin
        if (c?.file !== expected.file || c.name !== expected.context) {
          throw new SparError('conflict', 'The cluster changed: enter the password or token again')
        }
        if (origin !== new URL(expected.origin).origin) {
          throw new SparError('conflict', 'The URL changed: enter the password or token again')
        }
        calls.push(['SetMetricsSecret', id, secret])
      },
    })
    const dialog = within(await screen.findByRole('dialog', { name: 'Settings' }))
    const tab = (name: string) => userEvent.click(dialog.getByRole('tab', { name }))
    const save = () => userEvent.click(dialog.getByRole('button', { name: 'Save' }))
    const pick = (id: string) =>
      userEvent.selectOptions(dialog.getByRole('combobox', { name: 'Metrics cluster' }), id)
    const type = (secret: string) => userEvent.type(dialog.getByLabelText('Token'), secret)
    const rename = async () => {
      await tab('Kubeconfig files')
      await userEvent.click(dialog.getByRole('button', { name: 'Rename dev' }))
      const name = dialog.getByRole('textbox', { name: 'New name for dev' })
      await userEvent.clear(name)
      await userEvent.type(name, 'staging{enter}')
      await dialog.findByRole('button', { name: 'Rename staging' })
    }
    const stored = () => calls.filter((c) => c[0] === 'SetMetricsSecret')
    await dialog.findByRole('button', { name: 'Rename dev' })
    await tab('Metrics')
    await type('token-of-a')
    return { dialog, tab, save, pick, type, rename, stored, calls, world, closed: () => closed }
  }

  const moved = 'Contexts changed: enter the password or token again.'
  const urlChanged = 'The URL changed: enter the password or token again.'
  const alerted = async (d: ReturnType<typeof within>) => (await d.findByRole('alert')).textContent

  it.each([
    ['whose ID is gone', false],
    ['whose ID now names another cluster', true],
  ])('keeps the dialog open over a secret %s after a rename', async (_, both) => {
    const { dialog, save, rename, stored, calls, closed } = await open(both)
    await rename()
    // Said at once, whatever the tab.
    expect(await alerted(dialog)).toContain(moved)
    await save()
    await waitFor(() => expect(dialog.getByRole('alert')).toHaveTextContent('Settings saved. ' + moved))
    expect(calls).toContainEqual(['SaveSettings'])
    expect(stored()).toEqual([])
    expect(closed()).toBe(false)
  })

  it('stores the secret when nothing moved', async () => {
    const { save, calls, closed } = await open(true)
    await save()
    await waitFor(() => expect(closed()).toBe(true))
    expect(calls).toEqual([['SaveSettings'], ['SetMetricsSecret', 'dev', 'token-of-a']])
  })

  it('remembers each dropped secret until it is typed again', async () => {
    const { dialog, tab, save, pick, type, rename, stored, closed } = await open(true)
    await pick('dev@b')
    await type('token-of-b')
    await rename()
    expect(dialog.getAllByRole('listitem').filter((li) => li.textContent?.includes(moved))).toHaveLength(2)

    // Only the renamed one is typed again: the other stays listed.
    await tab('Metrics')
    await pick('staging')
    await type('token-of-a')
    const alert = dialog.getByRole('alert')
    expect(alert).toHaveTextContent('dev in /b')
    expect(alert).not.toHaveTextContent('in /a')
    await save()
    await waitFor(() => expect(dialog.getByRole('alert')).toHaveTextContent('Settings saved. '))
    expect(stored()).toEqual([['SetMetricsSecret', 'staging', 'token-of-a']])
    expect(closed()).toBe(false)

    // Dismissed, nothing holds the dialog.
    await userEvent.click(dialog.getByRole('button', { name: 'Dismiss dev' }))
    expect(dialog.queryByRole('alert')).not.toBeInTheDocument()
    await save()
    await waitFor(() => expect(closed()).toBe(true))
  })

  it.each([
    ['the kubeconfig was edited outside Spar', moved, (w: { moved: boolean }) => (w.moved = true)],
    [
      'the saved URL has another origin',
      urlChanged,
      (w: { savedURL: string }) => (w.savedURL = 'https://elsewhere.example'),
    ],
  ])('does not store a secret when %s', async (_, reason, change) => {
    const { dialog, save, stored, world, closed } = await open(true)
    change(world)
    await save()
    expect(await alerted(dialog)).toContain('Settings saved. ' + reason)
    expect(stored()).toEqual([])
    expect(closed()).toBe(false)
  })

  it('says contexts changed when the ID moved after only the path was edited', async () => {
    const { dialog, save, stored, world } = await open(true)
    await userEvent.type(dialog.getByRole('textbox', { name: 'URL' }), '/b')
    world.moved = true
    await save()
    expect(await alerted(dialog)).toContain('Settings saved. ' + moved)
    expect(stored()).toEqual([])
  })

  it('says it is the URL when only that changed after typing', async () => {
    const { dialog, save, stored } = await open(true)
    await userEvent.type(dialog.getByRole('textbox', { name: 'URL' }), '.other')
    await save()
    expect(await alerted(dialog)).toContain('Settings saved. ' + urlChanged)
    expect(stored()).toEqual([])
  })

  it('does not store a secret when the same Save changes the sources', async () => {
    const { dialog, tab, save, pick, type, stored, closed } = await open(true)
    await tab('Kubeconfig sources')
    await userEvent.type(dialog.getByRole('textbox', { name: 'Kubeconfig sources' }), '/b')
    await save()
    expect(await alerted(dialog)).toContain('Settings saved. ' + moved)
    expect(stored()).toEqual([])
    expect(closed()).toBe(false)

    // Its context is renamed too, so the old entry is dismissed by hand.
    await tab('Metrics')
    await pick('staging')
    await type('token-of-a')
    await userEvent.click(dialog.getByRole('button', { name: 'Dismiss dev' }))
    await save()
    await waitFor(() => expect(closed()).toBe(true))
    expect(stored()).toEqual([['SetMetricsSecret', 'staging', 'token-of-a']])
  })

  it('removes a saved secret of the cluster as it is after a rename', async () => {
    const { dialog, tab, pick, rename, stored } = await open(true)
    await rename()
    await tab('Metrics')
    await pick('staging')
    await userEvent.click(await dialog.findByRole('button', { name: 'Remove saved token' }))
    await waitFor(() => expect(stored()).toEqual([['SetMetricsSecret', 'staging', '']]))
  })
})
