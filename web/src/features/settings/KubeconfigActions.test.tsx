import { screen, waitFor } from '@testing-library/react'
import { useSavedRevision } from '@/features/forwards/forwardStore'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers } from '@/transport/memory'
import type { Settings } from '@/transport/types'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: [],
  cloudKubeconfigs: false,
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
