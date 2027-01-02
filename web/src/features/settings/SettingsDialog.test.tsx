import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useTheme } from '@/features/theme/theme'
import { boundTags, clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo, ClusterTags, Settings } from '@/transport/types'
import { useAppSettings } from './appSettings'
import { KubeconfigEditor } from './KubeconfigEditor'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: ['/home/u/.kube/config'],
  cloudKubeconfigs: false,
  configPath: '~/.spar/config.yaml',
  cloudKubeconfigDir: '/home/u/.spar/kubeconfigs',
  clusters: {},
  hotbar: ['c1'],
  informerGraceSeconds: 60,
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
}

beforeEach(() => {
  useTheme.getState().setTheme('system')
})

describe('SettingsDialog', () => {
  it('says which config file it saves to', async () => {
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => ({ ...SETTINGS, configPath: '~/work/spar-home/config.yaml' }),
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(dialog).findByText('Saved to ~/work/spar-home/config.yaml and applied without a restart.')).toBeInTheDocument()
  })

  it('SettingsDialog saves and applies theme', async () => {
    const saved: Settings[] = []
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      ListClusters: async () => [clusterInfo('c1', { name: 'prod-eks' })],
      GetSettings: async () => SETTINGS,
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })

    // Theme applies at once (a UI preference, not part of config.yaml).
    await userEvent.click(await within(dialog).findByRole('radio', { name: 'Dark' }))
    expect(useTheme.getState().theme).toBe('dark')

    const poll = within(dialog).getByRole('spinbutton', { name: 'Metrics poll (seconds)' })
    await userEvent.clear(poll)
    await userEvent.type(poll, '15')

    await userEvent.click(within(dialog).getByRole('tab', { name: 'Kubeconfig sources' }))
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'Kubeconfig sources' }), '/tmp/a.yaml{enter}/tmp/kube.d')

    await userEvent.click(within(dialog).getByRole('tab', { name: 'Clusters' }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'prod-eks production' }))

    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({
      metricsPollSeconds: 15,
      kubeconfigSources: ['/tmp/a.yaml', '/tmp/kube.d'],
      clusters: { c1: { production: true, readOnly: false } },
      hotbar: ['c1'],
    })
    expect(useAppSettings.getState().metricsPollSeconds).toBe(15)
  })

  it('switches the cloud folder separately from the source list', async () => {
    const saved: Settings[] = []
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => ({ ...SETTINGS, cloudKubeconfigs: true }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    await userEvent.click(await within(dialog).findByRole('tab', { name: 'Kubeconfig sources' }))
    const cloud = within(dialog).getByRole('checkbox', { name: /cloud accounts.*\.spar\/kubeconfigs/ })
    expect(cloud).toBeChecked()
    await userEvent.click(cloud)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0]).toMatchObject({ cloudKubeconfigs: false, kubeconfigSources: [] })
  })

  it('shows a save error inline and keeps the edits', async () => {
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => SETTINGS,
      SaveSettings: async () => {
        throw new SparError('invalid', 'informer grace (seconds) must be between 10 and 3600')
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    const grace = await within(dialog).findByRole('spinbutton', { name: 'Informer grace (seconds)' })
    await userEvent.clear(grace)
    await userEvent.type(grace, '5')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('must be between 10 and 3600')
    expect(grace).toHaveValue(5)
  })

  it('shows the config.yaml load error under General until a save succeeds', async () => {
    useAppSettings.getState().apply({ ...SETTINGS, configError: 'a copy was kept at /tmp/copy' })
    let configError: string | undefined = 'a copy was kept at /tmp/copy'
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => ({ ...SETTINGS, configError }),
      SaveSettings: async () => {
        configError = undefined
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('a copy was kept at /tmp/copy')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(useAppSettings.getState().configError).toBeUndefined())
  })

  it.each([
    ['a save clears', undefined],
    ['still reported after a save', ['costs: the CPU price must be between 0 and 1000000']],
  ])('lists config.yaml warnings and then those %s', async (_name, after) => {
    useAppSettings.getState().apply({ ...SETTINGS, configWarnings: ['unknown key logBuffer'] })
    let warnings: string[] | undefined = ['unknown key logBuffer']
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => ({ ...SETTINGS, configWarnings: warnings }),
      SaveSettings: async () => {
        warnings = after
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    const list = await within(dialog).findByRole('list', { name: 'config.yaml warnings' })
    expect(within(list).getByRole('listitem')).toHaveTextContent('unknown key logBuffer')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(useAppSettings.getState().configWarnings).toEqual(after))
  })

  it('opens the logs folder and names it', async () => {
    const { t } = await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      GetSettings: async () => SETTINGS,
      DiagnosticsInfo: async () => ({ logDir: '/home/u/.spar/logs' }),
      OpenLogsFolder: async () => {},
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(dialog).findByText('/home/u/.spar/logs')).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Open logs folder' }))
    expect(t.calls.map((c) => c[0])).toContain('OpenLogsFolder')
  })

  it('keeps the edits and shows no error when the user cancels the confirmation', async () => {
    const onOpenChange = vi.fn()
    let asked = 0
    await renderWithSpar(<SettingsDialog open onOpenChange={onOpenChange} />, {
      GetSettings: async () => SETTINGS,
      SaveSettings: async () => {
        asked++
        throw new SparError('forbidden', 'cancelled by user')
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    const save = await within(dialog).findByRole('button', { name: 'Save' })
    await userEvent.click(save)
    await waitFor(() => expect(save).toBeEnabled())
    expect(asked).toBe(1)
    expect(within(dialog).queryByRole('alert')).toBeNull()
    expect(onOpenChange).not.toHaveBeenCalled()
  })
})

describe('KubeconfigEditor', () => {
  it('KubeconfigEditor shows invalid error and keeps text', async () => {
    const writes: [string, string][] = []
    await renderWithSpar(<KubeconfigEditor path="/home/u/.kube/config" />, {
      ReadKubeconfig: async () => 'apiVersion: v1\nkind: Config\n',
      WriteKubeconfig: async (path, content) => {
        writes.push([path, content])
        if (content.includes('broken')) throw new SparError('invalid', 'invalid kubeconfig: yaml: line 3: did not find expected key')
      },
    })
    const editor = await screen.findByRole('textbox', { name: 'YAML editor' })
    expect(editor).toHaveValue('apiVersion: v1\nkind: Config\n')
    const save = screen.getByRole('button', { name: 'Save file' })
    expect(save).toBeDisabled() // nothing changed yet

    await userEvent.type(editor, 'broken: [[')
    await userEvent.click(save)
    expect(await screen.findByRole('alert')).toHaveTextContent('did not find expected key')
    expect(editor).toHaveValue('apiVersion: v1\nkind: Config\nbroken: [')

    await userEvent.clear(editor)
    await userEvent.type(editor, 'apiVersion: v1{enter}kind: Config{enter}current-context: a{enter}')
    await userEvent.click(save)
    await waitFor(() => expect(screen.queryByRole('alert')).toBeNull())
    expect(writes.at(-1)).toEqual(['/home/u/.kube/config', 'apiVersion: v1\nkind: Config\ncurrent-context: a\n'])
    expect(await screen.findByRole('status')).toHaveTextContent('Saved. A timestamped backup was kept as config.bak.<time>')
  })

  it('KubeconfigEditor stays quiet and keeps text when the user cancels the confirmation', async () => {
    await renderWithSpar(<KubeconfigEditor path="/a" />, {
      ReadKubeconfig: async () => '# a\n',
      WriteKubeconfig: async () => {
        throw new SparError('forbidden', 'cancelled by user')
      },
    })
    const editor = await screen.findByRole('textbox', { name: 'YAML editor' })
    await userEvent.type(editor, 'x')
    const save = screen.getByRole('button', { name: 'Save file' })
    await userEvent.click(save)
    await waitFor(() => expect(save).toBeEnabled())
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByRole('status')).toBeNull()
    expect(editor).toHaveValue('# a\nx')
  })

  it('asks before discarding unsaved kubeconfig edits on file switch or close', async () => {
    const onOpenChange = vi.fn()
    await renderWithSpar(<SettingsDialog open initialFile="/a" onOpenChange={onOpenChange} />, {
      GetSettings: async () => SETTINGS,
      ListKubeconfigFiles: async () => ['/a', '/b'],
      ReadKubeconfig: async (p) => `# ${p}\n`,
    })
    const editor = await screen.findByRole('textbox', { name: 'YAML editor' })
    await userEvent.type(editor, 'x')

    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpenChange).not.toHaveBeenCalled()
    expect(screen.getByRole('alert')).toHaveTextContent('unsaved changes')
    await userEvent.click(screen.getByRole('button', { name: 'Keep editing' }))
    expect(editor).toHaveValue('# /a\nx')

    // Another tab and back keeps the edit.
    await userEvent.click(screen.getByRole('tab', { name: 'General' }))
    await userEvent.click(screen.getByRole('tab', { name: 'Kubeconfig files' }))
    expect(screen.getByRole('textbox', { name: 'YAML editor' })).toHaveValue('# /a\nx')

    await userEvent.click(await screen.findByRole('button', { name: '/b' }))
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'YAML editor' })).toHaveValue('# /b\n'))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })
})

describe('SettingsDialog prices', () => {
  const open = async (costs: Settings['costs'], saved: Settings[]) => {
    await renderWithSpar(<SettingsDialog open initialTab="prices" onOpenChange={() => {}} />, {
      GetSettings: async () => ({ ...SETTINGS, costs }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    return screen.findByRole('dialog', { name: 'Settings' })
  }

  it('saves prices by product, family and default', async () => {
    const saved: Settings[] = []
    const dialog = await open({ currency: 'USD', gpuHour: { H100: 2.5 } }, saved)
    await userEvent.type(await within(dialog).findByRole('textbox', { name: 'CPU core per hour' }), '0.04')
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'Memory GiB per hour' }), '0.005')
    const currency = within(dialog).getByRole('textbox', { name: 'Currency' })
    await userEvent.clear(currency)
    await userEvent.type(currency, 'EUR')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Add GPU price' }))
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'GPU 2 name' }), 'default')
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'GPU 2 price per hour' }), '1')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].costs).toEqual({ currency: 'EUR', cpuCoreHour: 0.04, memoryGiBHour: 0.005, gpuHour: { H100: 2.5, default: 1 } })
  })

  it('refuses a negative or non-numeric price', async () => {
    const saved: Settings[] = []
    const dialog = await open(undefined, saved)
    const cpu = await within(dialog).findByRole('textbox', { name: 'CPU core per hour' })
    for (const bad of ['-1', 'abc']) {
      await userEvent.clear(cpu)
      await userEvent.type(cpu, bad)
      await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
      expect(await within(dialog).findByRole('alert')).toHaveTextContent('CPU core per hour must be a number, zero or more')
      expect(saved).toEqual([])
    }
  })

  it('drops removed GPU rows', async () => {
    const saved: Settings[] = []
    const dialog = await open({ currency: 'USD', gpuHour: { H100: 2.5 } }, saved)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Remove GPU price 1' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].costs).toBeUndefined()
  })
})

describe('SettingsDialog cluster prices', () => {
  const COSTS = { currency: 'EUR', cpuCoreHour: 0.04, gpuHour: { H100: 2.5 } }
  const eks = clusterInfo('c1', { name: 'prod-eks' })
  const infos = [eks, clusterInfo('c2', { name: 'lab' })]
  const open = async (clusters: Settings['clusters'], saved: Settings[], initialCluster?: string) => {
    await renderWithSpar(<SettingsDialog open initialTab="prices" initialCluster={initialCluster} onOpenChange={() => {}} />, {
      ListClusters: async () => infos,
      GetSettings: async () => ({
        ...SETTINGS,
        costs: COSTS,
        clusters: Object.fromEntries(
          Object.entries(clusters).map(([id, tags]) => [id, boundTags(infos.find((i) => i.id === id)!, tags)]),
        ),
      }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    return screen.findByRole('dialog', { name: 'Settings' })
  }
  const select = (dialog: HTMLElement, name: string) =>
    userEvent.selectOptions(within(dialog).getByRole('combobox', { name: 'Prices for' }), name)
  const save = async (dialog: HTMLElement, saved: Settings[]) => {
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved).toHaveLength(1))
    return saved[0]
  }

  it('starts a cluster from a copy of the default prices', async () => {
    const saved: Settings[] = []
    const dialog = await open({}, saved)
    await within(dialog).findByRole('combobox', { name: 'Prices for' })
    await select(dialog, 'lab')
    const useDefault = within(dialog).getByRole('checkbox', { name: 'Use default prices' })
    expect(useDefault).toBeChecked()
    expect(within(dialog).queryByRole('textbox', { name: 'CPU core per hour' })).toBeNull()
    await userEvent.click(useDefault)
    const cpu = within(dialog).getByRole('textbox', { name: 'CPU core per hour' })
    expect(cpu).toHaveValue('0.04')
    expect(within(dialog).getByRole('textbox', { name: 'GPU 1 name' })).toHaveValue('H100')
    await userEvent.clear(cpu)
    await userEvent.type(cpu, '0.1')
    // Switching away keeps the unsaved prices; the default ones are untouched.
    await select(dialog, 'Default')
    expect(within(dialog).getByRole('textbox', { name: 'CPU core per hour' })).toHaveValue('0.04')
    const sent = await save(dialog, saved)
    expect(sent.costs).toEqual(COSTS)
    expect(sent.clusters).toEqual({
      c2: { file: '/home/u/.kube/config', context: 'lab', production: false, readOnly: false, costs: { ...COSTS, cpuCoreHour: 0.1 } },
    })
  })

  it('opens on the given cluster and returns it to the default prices', async () => {
    const saved: Settings[] = []
    const dialog = await open({ c1: { production: true, readOnly: false, costs: { cpuCoreHour: 1 } } }, saved, 'c1')
    expect(await within(dialog).findByRole('textbox', { name: 'CPU core per hour' })).toHaveValue('1')
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'Use default prices' }))
    expect((await save(dialog, saved)).clusters).toEqual({ c1: boundTags(eks, { production: true, readOnly: false }) })
  })

  it('saves a guard change without touching stored bad prices', async () => {
    const saved: Settings[] = []
    const stored = boundTags(eks, { production: false, readOnly: false, costs: { cpuCoreHour: -1 } })
    await renderWithSpar(<SettingsDialog open onOpenChange={() => {}} />, {
      ListClusters: async () => [clusterInfo('c1', { name: 'prod-eks' })],
      GetSettings: async () => ({ ...SETTINGS, costs: { currency: 'USD', cpuCoreHour: -1 }, clusters: { c1: stored } }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    await userEvent.click(await within(dialog).findByRole('tab', { name: 'Clusters' }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: 'prod-eks read-only' }))
    const sent = await save(dialog, saved)
    expect(sent.costs).toEqual({ currency: 'USD', cpuCoreHour: -1 })
    expect(sent.clusters.c1).toEqual({ ...stored, readOnly: true })
  })

  it('saves edited cluster prices together with its cleaned metrics source', async () => {
    const saved: Settings[] = []
    const metrics = { mode: 'off', url: 'https://left.over' } as const
    const dialog = await open({ c1: { production: false, readOnly: false, metrics, costs: { cpuCoreHour: 1 } } }, saved, 'c1')
    const cpu = await within(dialog).findByRole('textbox', { name: 'CPU core per hour' })
    await userEvent.clear(cpu)
    await userEvent.type(cpu, '2')
    expect((await save(dialog, saved)).clusters.c1).toStrictEqual({
      file: eks.file,
      context: eks.name,
      production: false,
      readOnly: false,
      metrics: { mode: 'off' },
      costs: { cpuCoreHour: 2 },
    })
  })

  it('keeps an empty override and names the cluster of a bad price', async () => {
    const saved: Settings[] = []
    const dialog = await open({ c1: { production: false, readOnly: false, costs: { cpuCoreHour: 1 } } }, saved, 'c1')
    const cpu = await within(dialog).findByRole('textbox', { name: 'CPU core per hour' })
    await userEvent.clear(cpu)
    await userEvent.type(cpu, '-1')
    await select(dialog, 'Default')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('prod-eks: CPU core per hour must be a number, zero or more')
    expect(saved).toEqual([])
    await select(dialog, 'prod-eks')
    await userEvent.clear(within(dialog).getByRole('textbox', { name: 'CPU core per hour' }))
    expect((await save(dialog, saved)).clusters.c1.costs).toEqual({})
  })
})

describe('SettingsDialog and cluster IDs that move', () => {
  const NOTE = 'Clusters changed while Settings was open; settings were kept with their contexts.'
  const flags = (file: string, context: string, over: Partial<ClusterTags> = {}): ClusterTags => ({
    production: false,
    readOnly: false,
    ...over,
    file,
    context,
  })

  async function open(infos: ClusterInfo[], handlers: MemoryHandlers) {
    const closed: boolean[] = []
    const r = await renderWithSpar(<SettingsDialog open onOpenChange={(o) => closed.push(o)} />, {
      ListClusters: async () => infos,
      ...handlers,
    })
    const dialog = await screen.findByRole('dialog', { name: 'Settings' })
    await userEvent.click(await within(dialog).findByRole('tab', { name: 'Clusters' }))
    const box = (name: string) => within(dialog).getByRole('checkbox', { name })
    const save = () => userEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
    return { ...r, dialog, box, save, closed }
  }

  it('sends every entry with its context, a new one included, and closes', async () => {
    const saved: Settings[] = []
    let stored = { ...SETTINGS, clusters: { c1: flags('/a', 'prod', { production: true }) } }
    const d = await open(
      [clusterInfo('c1', { name: 'prod', file: '/a' }), clusterInfo('c2', { name: 'lab', file: '/b' })],
      {
        GetSettings: async () => stored,
        SaveSettings: async (s) => {
          saved.push(s)
          stored = s as typeof stored
        },
      },
    )
    await userEvent.click(d.box('lab production'))
    await d.save()

    await waitFor(() => expect(d.closed).toEqual([false]))
    expect(saved[0].clusters).toEqual({
      c1: flags('/a', 'prod', { production: true }),
      c2: flags('/b', 'lab', { production: true }),
    })
    expect(within(d.dialog).queryByText(NOTE)).not.toBeInTheDocument()
  })

  it('shows and edits the flags of the context that has the ID now', async () => {
    const saved: Settings[] = []
    // Loaded while /a's context was "dev"; now /b's is.
    const d = await open([clusterInfo('dev', { file: '/b' }), clusterInfo('staging', { file: '/a' })], {
      GetSettings: async () => ({ ...SETTINGS, clusters: { dev: flags('/a', 'staging', { production: true }) } }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    expect(d.box('staging production')).toBeChecked()
    expect(d.box('dev production')).not.toBeChecked()

    await userEvent.click(d.box('dev read-only'))
    await d.save()

    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters).toEqual({
      staging: flags('/a', 'staging', { production: true }),
      dev: flags('/b', 'dev', { readOnly: true }),
    })
  })

  it('stays open and says so when the save moved an entry to another ID', async () => {
    let stored: Settings = { ...SETTINGS, clusters: { dev: flags('/a', 'dev', { production: true }) } }
    const infos = [clusterInfo('dev', { file: '/a' })]
    const d = await open(infos, {
      GetSettings: async () => stored,
      SaveSettings: async () => {
        // Another file's context has the ID "dev" now.
        infos[0] = clusterInfo('dev', { file: '/b' })
        stored = { ...SETTINGS, clusters: { 'unbound/1/dev': flags('/a', 'dev', { production: true }) } }
      },
    })
    await d.save()

    expect(await within(d.dialog).findByRole('status')).toHaveTextContent(NOTE)
    expect(d.closed).toEqual([])

    await d.save()
    await waitFor(() => expect(d.closed).toEqual([false]))
  })

  it('lists, and does not store, a secret whose context lost its ID', async () => {
    const secrets: unknown[] = []
    const metrics = { mode: 'url', url: 'https://prom.example', auth: 'bearer' } as const
    const d = await open([clusterInfo('dev', { file: '/a' })], {
      GetSettings: async () => ({ ...SETTINGS, clusters: { dev: flags('/a', 'dev', { metrics }) } }),
      MetricsSource: async () => ({ mode: 'url', origin: 'configured', endpoint: 'prom.example', tenant: false, secretSet: false, dcgm: false }),
      SaveSettings: async () => {},
      SetMetricsSecret: async (...args) => {
        secrets.push(args)
      },
    })
    await userEvent.click(within(d.dialog).getByRole('tab', { name: 'Metrics' }))
    await userEvent.type(within(d.dialog).getByLabelText('Token'), 'tok')
    act(() => d.clusters.setState({ clusters: [clusterInfo('dev', { file: '/b' })] }))
    await d.save()

    expect(await within(d.dialog).findByText(/\(dev in \/a\)/)).toBeInTheDocument()
    expect(secrets).toEqual([])
  })

  it('keeps a hand-written entry off the context that has its ID now', async () => {
    const saved: Settings[] = []
    const legacy = { production: true, readOnly: false }
    const d = await open([clusterInfo('dev', { file: '/a' })], {
      GetSettings: async () => ({ ...SETTINGS, clusters: { dev: legacy } }),
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    expect(d.box('dev production')).not.toBeChecked()

    await userEvent.click(d.box('dev read-only'))
    await d.save()

    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters).toEqual({ dev: flags('/a', 'dev', { readOnly: true }), 'unbound/1/dev': legacy })
  })

  it('keeps unsaved prices of two contexts that had one ID in turn', async () => {
    const saved: Settings[] = []
    const d = await open([clusterInfo('dev', { file: '/a' })], {
      GetSettings: async () => SETTINGS,
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    await userEvent.click(within(d.dialog).getByRole('tab', { name: 'Prices' }))
    const price = async (value: string) => {
      await userEvent.selectOptions(within(d.dialog).getByRole('combobox', { name: 'Prices for' }), 'dev')
      await userEvent.click(within(d.dialog).getByRole('checkbox', { name: 'Use default prices' }))
      await userEvent.type(within(d.dialog).getByRole('textbox', { name: 'CPU core per hour' }), value)
    }
    await price('1')
    act(() => d.clusters.setState({ clusters: [clusterInfo('dev', { file: '/b' })] }))
    await price('2')
    await d.save()

    await waitFor(() => expect(saved).toHaveLength(1))
    expect(Object.values(saved[0].clusters)).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ file: '/a', context: 'dev', costs: { cpuCoreHour: 1 } }),
        expect.objectContaining({ file: '/b', context: 'dev', costs: { cpuCoreHour: 2 } }),
      ]),
    )
  })

  it('reads a hand-written entry again once its context is listed', async () => {
    const saved: Settings[] = []
    let stored: Settings = { ...SETTINGS, clusters: { dev: { production: true, readOnly: false } } }
    const d = await open([clusterInfo('other', { file: '/a' })], {
      GetSettings: async () => stored,
      SaveSettings: async (s) => {
        saved.push(s)
      },
    })
    await userEvent.click(d.box('other read-only'))

    // The context appears, and Spar binds the entry to it.
    stored = { ...SETTINGS, clusters: { dev: flags('/b', 'dev', { production: true }) } }
    act(() => d.clusters.setState({ clusters: [clusterInfo('other', { file: '/a' }), clusterInfo('dev', { file: '/b' })] }))

    await waitFor(() => expect(d.box('dev production')).toBeChecked())
    expect(d.box('other read-only')).toBeChecked()
    await userEvent.click(d.box('dev read-only'))
    await d.save()
    await waitFor(() => expect(saved).toHaveLength(1))
    expect(saved[0].clusters).toEqual({
      other: flags('/a', 'other', { readOnly: true }),
      dev: flags('/b', 'dev', { production: true, readOnly: true }),
    })
  })
})
