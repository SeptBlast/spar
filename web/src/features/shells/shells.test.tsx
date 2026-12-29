import { act, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, onTestFinished } from 'vitest'
import { useActionRequest } from '@/features/actions/actionStore'
import { NODE_SHELL_DISABLED } from '@/features/actions/useClusterGuards'
import { WorkloadActionHost } from '@/features/actions/WorkloadActionHost'
import { DetailActions } from '@/features/details/overviews/DetailActions'
import { useAppSettings } from '@/features/settings/appSettings'
import { Dock } from '@/features/dock/Dock'
import { buildCommands, type CommandContext } from '@/features/palette/commands'
import { LeftoverShellBanner } from './LeftoverShellBanner'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { ClusterInfo, ObjectRef, SparEvent } from '@/transport/types'

const DEPLOY: ObjectRef = { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespace: 'ml', name: 'api' }
const POD: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml', name: 'api-1' }
const NODE: ObjectRef = { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' }, namespace: '', name: 'n1' }

beforeEach(() => useActionRequest.setState({ request: null }))

const callsOf = (t: MemoryTransport, m: string) => t.calls.filter((c) => c[0] === m).map((c) => c.slice(1))

async function setup(objRef: ObjectRef, tags: Partial<ClusterInfo['tags']> = {}, handlers: MemoryHandlers = {}) {
  const r = await renderWithSpar(
    <>
      <DetailActions objRef={objRef} readOnly={!!tags.readOnly} deleted={false} onEdit={() => {}} onDelete={() => {}} onLogs={() => {}} onShell={() => {}} />
      <WorkloadActionHost />
      <Dock />
    </>,
    {
      ListClusters: async () => [clusterInfo('c1', { tags: { production: false, readOnly: false, ...tags } })],
      SubscribeObject: async () => 'sub',
      GetSettings: async () => ({ debugImage: 'netshoot' }) as never,
      CloseSession: async () => {},
      ...handlers,
    },
  )
  await act(() => r.clusters.getState().connect('c1'))
  return r
}

describe('logs of all pods', () => {
  fakeLayout()

  const data = (over: Partial<Extract<SparEvent, { type: 'session-data' }>>): SparEvent => ({ type: 'session-data', sessionId: 's1', ...over })

  it('merges sources, filters them, searches across them and downloads with prefixes', async () => {
    const saved: string[][] = []
    const { t } = await setup(DEPLOY, {}, {
      OpenMultiLogs: async () => 's1',
      SaveTextFile: async (name, content) => {
        saved.push([name, content])
        return true
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Logs (all pods)' }))
    expect(callsOf(t, 'OpenMultiLogs')).toEqual([
      [{ cluster: 'c1', namespace: 'ml', resource: 'deployments', name: 'api', selector: '', container: '', follow: true, timestamps: false, tailLines: 100 }],
    ])

    act(() => {
      t.emit(data({ source: 'api-1/app', sourceState: 'streaming' }))
      t.emit(data({ source: 'api-1/app', lines: ['boot ok', 'GET /'] }))
      // A pod created during a rollout joins; the old one ends.
      t.emit(data({ source: 'api-2/app', sourceState: 'streaming' }))
      t.emit(data({ source: 'api-2/app', lines: ['boot failed'] }))
      t.emit(data({ source: 'api-1/app', sourceState: 'ended' }))
      t.emit(data({ source: 'api-9/app', sourceState: 'skipped' }))
      t.emit(data({ source: 'api-2/app', sourceState: 'reconnecting' }))
    })
    const legend = screen.getByRole('group', { name: 'Log sources' })
    expect(within(legend).getByRole('button', { name: /api-1\/app\s*\(ended\)/ })).toBeInTheDocument()
    expect(legend).toHaveTextContent('1 source not shown')
    expect(within(legend).getByRole('button', { name: /api-2\/app\s*\(reconnecting\)/ })).toBeInTheDocument()
    const lines = () => screen.getAllByTestId('log-line').map((l) => l.textContent)
    expect(lines()).toEqual(['api-1/appboot ok', 'api-1/appGET /', 'api-2/appboot failed'])

    await userEvent.type(screen.getByRole('searchbox', { name: 'Search logs' }), 'boot')
    expect(lines()).toEqual(['api-1/appboot ok', 'api-2/appboot failed'])
    await userEvent.click(within(legend).getByRole('button', { name: /api-1/ }))
    expect(lines()).toEqual(['api-2/appboot failed'])

    await userEvent.click(screen.getByRole('button', { name: 'Download' }))
    expect(saved).toEqual([['api-all-pods.log', '[api-1/app] boot ok\n[api-1/app] GET /\n[api-2/app] boot failed\n']])

    // Narrowing to one container restarts the stream.
    await userEvent.selectOptions(screen.getByRole('combobox', { name: 'Container' }), 'app')
    expect(callsOf(t, 'OpenMultiLogs').at(-1)).toEqual([expect.objectContaining({ container: 'app' })])
  })

  it('keeps the legend bounded: skipped sources are counted, ended ones leave with their lines', async () => {
    useAppSettings.setState({ logBufferLines: 2 })
    onTestFinished(() => useAppSettings.setState(useAppSettings.getInitialState()))
    const { t } = await setup(DEPLOY, {}, { OpenMultiLogs: async () => 's1' })
    await userEvent.click(screen.getByRole('button', { name: 'Logs (all pods)' }))
    act(() => {
      t.emit(data({ source: 'api-1/app', sourceState: 'streaming' }))
      t.emit(data({ source: 'api-1/app', lines: ['old'] }))
      t.emit(data({ source: 'api-1/app', sourceState: 'ended' }))
      t.emit(data({ source: 'api-9/app', sourceState: 'skipped' }))
      t.emit(data({ source: 'api-2/app', sourceState: 'streaming' }))
    })
    const legend = screen.getByRole('group', { name: 'Log sources' })
    expect(within(legend).getAllByRole('button').map((b) => b.textContent)).toEqual(['api-1/app(ended)', 'api-2/app'])
    expect(legend).toHaveTextContent('1 source not shown')

    act(() => t.emit(data({ source: 'api-2/app', lines: ['a', 'b'] })))
    expect(within(legend).getAllByRole('button').map((b) => b.textContent)).toEqual(['api-2/app'])
  })

  it('writes source names in the text colour, with the source colour as an accent', async () => {
    const { t } = await setup(DEPLOY, {}, { OpenMultiLogs: async () => 's1' })
    await userEvent.click(screen.getByRole('button', { name: 'Logs (all pods)' }))
    act(() => {
      t.emit(data({ source: 'api-1/app', sourceState: 'streaming' }))
      t.emit(data({ source: 'api-1/app', lines: ['boot'] }))
    })
    const name = within(screen.getByTestId('log-line')).getByText('api-1/app')
    expect(name.style.color).toBe('')
    expect((name.querySelector('[aria-hidden]') as HTMLElement).style.background).not.toBe('')
  })

  it('stays available on a read-only cluster', async () => {
    await setup(DEPLOY, { readOnly: true })
    expect(screen.getByRole('button', { name: 'Logs (all pods)' })).toBeEnabled()
  })
})

describe('debug container', () => {
  it('picks target and image, warns it stays, and opens a terminal tab', async () => {
    const { t, dock } = await setup(POD, {}, { OpenDebug: async () => 'd1' })
    await userEvent.click(screen.getByRole('button', { name: 'Debug' }))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('stays in the pod spec until the pod is deleted')
    act(() =>
      t.emit({ type: 'object', subId: 'sub', object: { spec: { containers: [{ name: 'app' }, { name: 'proxy' }] } } }),
    )
    expect(within(dialog).getByPlaceholderText('netshoot')).toHaveValue('')
    await userEvent.selectOptions(within(dialog).getByRole('combobox'), 'proxy')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Start debug container' }))
    expect(callsOf(t, 'OpenDebug')).toEqual([[{ cluster: 'c1', namespace: 'ml', pod: 'api-1', target: 'proxy', image: '', command: [] }]])
    expect(dock.getState().tabs.map((x) => [x.kind, x.status])).toEqual([['debug', 'live']])
    // Its tab is not restored: reopening would add another container.
    expect(dock.getState().serialize().tabs).toEqual([])
  })

  it('sends a quoted command as the shell would split it', async () => {
    const { t } = await setup(POD, {}, { OpenDebug: async () => 'd1' })
    await userEvent.click(screen.getByRole('button', { name: 'Debug' }))
    const dialog = await screen.findByRole('dialog')
    const command = within(dialog).getByRole('textbox', { name: 'Command (optional)' })
    const start = within(dialog).getByRole('button', { name: 'Start debug container' })
    await userEvent.type(command, "printf '%s\\n' 'hello world")
    expect(start).toBeDisabled()
    expect(within(dialog).getByRole('alert')).toHaveTextContent('Close the quote')
    await userEvent.type(command, "'")
    await userEvent.click(start)
    expect(callsOf(t, 'OpenDebug')).toEqual([[expect.objectContaining({ command: ['printf', '%s\\n', 'hello world'] })]])
  })

  it('is disabled on a read-only cluster', async () => {
    await setup(POD, { readOnly: true })
    expect(screen.getByRole('button', { name: 'Debug' })).toBeDisabled()
  })
})

describe('node shell', () => {
  it('is disabled with a reason until the cluster enables it', async () => {
    const { t } = await setup(NODE)
    const button = screen.getByRole('button', { name: 'Shell' })
    expect(button).toBeDisabled()
    expect(button.parentElement?.parentElement).toHaveAttribute('title', NODE_SHELL_DISABLED)
    expect(callsOf(t, 'OpenNodeShell')).toEqual([])
  })

  it('opens a tab that says it is a privileged node shell', async () => {
    const { t } = await setup(NODE, { nodeShell: true }, { OpenNodeShell: async () => 'n1' })
    await userEvent.click(screen.getByRole('button', { name: 'Shell' }))
    expect(callsOf(t, 'OpenNodeShell')).toEqual([[NODE]])
    expect(screen.getByRole('tab', { name: /node shell n1 \(privileged\)/ })).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('Privileged node shell on n1')
  })
})

describe('after a webview reload', () => {
  it('tells the backend that a new page started', async () => {
    const { t } = await renderWithSpar(<Dock />)
    expect(callsOf(t, 'FrontendReady')).toEqual([[]])
  })
})

describe('a node shell pod that could not be deleted', () => {
  it('is reported until dismissed', async () => {
    const { t } = await renderWithSpar(<LeftoverShellBanner />)
    act(() => t.emit({ type: 'node-shell-leftover', error: { code: 'internal', message: 'pod kube-system/x could not be deleted' } }))
    expect(screen.getByRole('alert')).toHaveTextContent('kube-system/x')
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('palette', () => {
  const commands = (selection: ObjectRef, over: Partial<CommandContext> = {}) =>
    buildCommands({
      clusters: [],
      types: [],
      gvr: selection.gvr,
      rows: [],
      selection,
      readOnly: false,
      theme: 'system',
      ...over,
      run: {
        activate() {},
        goToType() {},
        select() {},
        action() {},
        setTheme() {},
        toggleDock() {},
        toggleDebug() {},
        multiLogs() {},
        debug() {},
        nodeShell() {},
      },
    }).filter((c) => ['action:multilogs', 'action:debug', 'action:node-shell'].includes(c.id))

  it('offers each kind its own, with the reason when it cannot run', () => {
    const of = (ref: ObjectRef, over?: Partial<CommandContext>) => commands(ref, over).map((c) => [c.id, c.disabled])
    expect(of(DEPLOY, { readOnly: true })).toEqual([['action:multilogs', undefined]])
    expect(of(POD, { readOnly: true })).toEqual([['action:debug', 'Cluster is read-only']])
    expect(of(NODE)).toEqual([['action:node-shell', NODE_SHELL_DISABLED]])
    expect(of(NODE, { nodeShell: true })).toEqual([['action:node-shell', undefined]])
  })
})
