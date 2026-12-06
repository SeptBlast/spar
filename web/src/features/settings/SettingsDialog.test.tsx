import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { useTheme } from '@/features/theme/theme'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { Settings } from '@/transport/types'
import { useAppSettings } from './appSettings'
import { KubeconfigEditor } from './KubeconfigEditor'
import { SettingsDialog } from './SettingsDialog'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const SETTINGS: Settings = {
  kubeconfigSources: [],
  defaultSources: ['/home/u/.kube/config'],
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
    expect(await screen.findByRole('status')).toHaveTextContent('Saved. A backup was kept as config.bak')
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
