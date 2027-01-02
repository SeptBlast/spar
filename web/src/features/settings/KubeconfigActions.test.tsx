import { screen, waitFor } from '@testing-library/react'
import { useSavedRevision } from '@/features/forwards/forwardStore'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { boundTags, clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers } from '@/transport/memory'
import type { Settings } from '@/transport/types'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: [],
  cloudKubeconfigs: false,
  configPath: '~/.spar/config.yaml',
  cloudKubeconfigDir: '/home/u/.spar/kubeconfigs',
  clusters: { old: { production: true, readOnly: false } },
  hotbar: [],
  informerGraceSeconds: 60,
  logBufferLines: 10_000,
  metricsPollSeconds: 15,
}

const config = (name: string) => `contexts:\n- name: ${name}\n  context:\n    cluster: k\n    namespace: team-a\n`

async function open(over: MemoryHandlers = {}) {
  let text = config('dev')
  let settings = SETTINGS
  const r = await renderWithSpar(<SettingsDialog open initialFile="/kube" onOpenChange={() => {}} />, {
    GetSettings: async () => settings,
    ListKubeconfigFiles: async () => ['/kube'],
    ReadKubeconfig: async () => text,
    RenameContext: async (_p, _old, name) => {
      text = config(name)
      settings = { ...SETTINGS, clusters: { renamed: { production: true, readOnly: false } } }
    },
    DeleteContext: async () => {
      text = 'contexts: []\n'
    },
    SetContextNamespace: async () => {},
    SaveSettings: async () => {},
    ...over,
  })
  await screen.findByRole('button', { name: 'Rename dev' })
  const calls = (m: string) => r.t.calls.filter((c) => c[0] === m)
  return { ...r, calls }
}

describe('KubeconfigEditor context actions', () => {
  it('renames a context, reloads the file and saves the refreshed cluster tags', async () => {
    const { calls } = await open()
    const revision = useSavedRevision.getState().revision
    await userEvent.click(screen.getByRole('button', { name: 'Rename dev' }))
    const input = screen.getByRole('textbox', { name: 'New name for dev' })
    await userEvent.clear(input)
    await userEvent.type(input, 'staging{enter}')
    expect(calls('RenameContext')).toEqual([['RenameContext', '/kube', 'dev', 'staging']])
    // An open Port forwards tab reads the moved saved forwards again.
    await waitFor(() => expect(useSavedRevision.getState().revision).toBeGreaterThan(revision))
    expect(await screen.findByRole('button', { name: 'Rename staging' })).toBeInTheDocument()
    expect(screen.getByRole('textbox', { name: 'YAML editor' })).toHaveValue(config('staging'))
    await waitFor(() => expect(calls('ListClusters').length).toBeGreaterThan(1))

    // Settings' Save must not write back the pre-rename tags.
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(calls('SaveSettings')).toHaveLength(1))
    expect((calls('SaveSettings')[0][1] as Settings).clusters).toEqual({ renamed: { production: true, readOnly: false } })
  })

  const priced = async () => {
    const info = (name: string) => clusterInfo(`id-${name}`, { name, file: '/kube' })
    const tags = { production: true, readOnly: false, costs: { cpuCoreHour: 1 } }
    const before = { ...SETTINGS, clusters: { 'id-dev': boundTags(info('dev'), tags) } }
    const after = { ...SETTINGS, clusters: { 'id-staging': boundTags(info('staging'), tags) } }
    let name = 'dev'
    let text = config(name)
    const r = await open({
      ListClusters: async () => [info(name)],
      GetSettings: async () => (name === 'dev' ? before : after),
      ReadKubeconfig: async () => text,
      RenameContext: async (_p, _old, to) => {
        name = to
        text = config(to)
      },
      DeleteContext: async () => {
        name = 'gone'
        text = 'contexts: []\n'
      },
    })
    // Edit the cluster's prices, then go back to the file.
    await userEvent.click(screen.getByRole('tab', { name: 'Prices' }))
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Prices for' }), 'dev')
    const cpu = screen.getByRole('textbox', { name: 'CPU core per hour' })
    await userEvent.clear(cpu)
    await userEvent.type(cpu, '5')
    await userEvent.click(screen.getByRole('tab', { name: 'Kubeconfig files' }))
    const saved = async () => {
      await userEvent.click(screen.getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(r.calls('SaveSettings')).toHaveLength(1))
      return (r.calls('SaveSettings')[0][1] as Settings).clusters
    }
    return { ...r, saved }
  }

  it('moves unsaved cluster prices to the renamed context', async () => {
    const { saved, calls } = await priced()
    await userEvent.click(screen.getByRole('button', { name: 'Rename dev' }))
    const input = screen.getByRole('textbox', { name: 'New name for dev' })
    await userEvent.clear(input)
    await userEvent.type(input, 'staging{enter}')
    await screen.findByRole('button', { name: 'Rename staging' })
    await waitFor(() => expect(calls('ListClusters').length).toBeGreaterThan(1))
    expect(await saved()).toEqual({
      'id-staging': { file: '/kube', context: 'staging', production: true, readOnly: false, costs: { cpuCoreHour: 5 } },
    })
  })

  it('drops unsaved cluster prices of a context that is gone', async () => {
    const { saved, calls } = await priced()
    await userEvent.click(screen.getByRole('button', { name: 'Delete dev' }))
    await userEvent.click(screen.getByRole('button', { name: 'Delete context' }))
    await waitFor(() => expect(calls('ListClusters').length).toBeGreaterThan(1))
    expect(Object.keys(await saved())).toEqual(['id-staging'])
    expect((calls('SaveSettings')[0][1] as Settings).clusters['id-staging'].costs).toEqual({ cpuCoreHour: 1 })
  })

  it('deletes a context only after a confirmation', async () => {
    const { calls } = await open()
    await userEvent.click(screen.getByRole('button', { name: 'Delete dev' }))
    expect(calls('DeleteContext')).toEqual([])
    await userEvent.click(screen.getByRole('button', { name: 'Delete context' }))
    expect(calls('DeleteContext')).toEqual([['DeleteContext', '/kube', 'dev']])
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Rename dev' })).toBeNull())
  })

  it('sets a context namespace', async () => {
    const { calls } = await open()
    await userEvent.click(screen.getByRole('button', { name: 'Set namespace of dev' }))
    const input = screen.getByRole('textbox', { name: 'Namespace of dev' })
    expect(input).toHaveValue('team-a')
    await userEvent.clear(input)
    await userEvent.type(input, 'ml{enter}')
    expect(calls('SetContextNamespace')).toEqual([['SetContextNamespace', '/kube', 'dev', 'ml']])
  })

  it('stays quiet when the user cancels the native confirmation', async () => {
    const { calls } = await open({
      DeleteContext: async () => {
        throw new SparError('forbidden', 'cancelled by user')
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Delete dev' }))
    await userEvent.click(screen.getByRole('button', { name: 'Delete context' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Delete context' })).toBeEnabled())
    expect(calls('DeleteContext')).toHaveLength(1)
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('shows any other failure', async () => {
    await open({
      SetContextNamespace: async () => {
        throw new SparError('invalid', 'invalid namespace')
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Set namespace of dev' }))
    await userEvent.click(screen.getByRole('button', { name: 'Apply' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('invalid namespace')
  })

  it('waits for unsaved text to be saved', async () => {
    await open()
    await userEvent.type(screen.getByRole('textbox', { name: 'YAML editor' }), 'x')
    expect(screen.getByRole('button', { name: 'Rename dev' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Delete dev' })).toBeDisabled()
  })
})
