import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { DetailActions } from '@/features/details/overviews/DetailActions'
import { Dock } from '@/features/dock/Dock'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { usePanes } from '@/state/panes'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { ClusterInfo, DrainOptions, DrainPlan, GVR, ObjectRef, Row, SparEvent } from '@/transport/types'
import { useActionRequest } from './actionStore'
import { READ_ONLY_TOOLTIP } from './useClusterGuards'
import { actionsFor, type WorkloadAction } from './workloadActions'
import { WorkloadActionHost } from './WorkloadActionHost'

const DEPLOYMENTS: GVR = { group: 'apps', version: 'v1', resource: 'deployments' }
const DEPLOY: ObjectRef = { cluster: 'c1', gvr: DEPLOYMENTS, namespace: 'ml', name: 'api' }
const CRON: ObjectRef = { cluster: 'c1', gvr: { group: 'batch', version: 'v1', resource: 'cronjobs' }, namespace: 'ml', name: 'nightly' }
const NODES: GVR = { group: '', version: 'v1', resource: 'nodes' }
const NODE: ObjectRef = { cluster: 'c1', gvr: NODES, namespace: '', name: 'n1' }

beforeEach(() => useActionRequest.setState({ request: null }))

const cluster = (tags: Partial<ClusterInfo['tags']>): MemoryHandlers => ({
  ListClusters: async () => [clusterInfo('c1', { tags: { production: false, readOnly: false, ...tags } })],
})

/** The host and dock over a connected cluster, with `action` requested. */
async function open(action: WorkloadAction, targets: ObjectRef[], handlers: MemoryHandlers) {
  const r = await renderWithSpar(
    <>
      <WorkloadActionHost />
      <Dock />
    </>,
    handlers,
  )
  await act(() => r.clusters.getState().connect('c1'))
  act(() => useActionRequest.getState().open(action, targets))
  return r
}

const callsOf = (t: MemoryTransport, m: string) => t.calls.filter((c) => c[0] === m).map((c) => c.slice(1))

describe('applicable actions', () => {
  it('lists each kind its own actions and nothing for others', () => {
    const of = (group: string, resource: string) => actionsFor({ group, version: 'v1', resource })
    expect(of('apps', 'deployments')).toEqual(['scale', 'restart', 'pause', 'resume', 'undo'])
    expect(of('apps', 'statefulsets')).toEqual(['scale', 'restart', 'undo'])
    expect(of('apps', 'daemonsets')).toEqual(['restart', 'undo'])
    expect(of('apps', 'replicasets')).toEqual(['scale'])
    expect(of('batch', 'cronjobs')).toEqual(['trigger', 'suspend', 'unsuspend'])
    expect(of('', 'nodes')).toEqual(['cordon', 'uncordon', 'drain'])
    expect(of('', 'pods')).toEqual(['forward'])
    expect(of('', 'services')).toEqual(['forward'])
    expect(of('example.com', 'deployments')).toEqual([])
  })
})

describe('detail action bar', () => {
  const bar = (objRef: ObjectRef, readOnly: boolean) => (
    <DetailActions
      objRef={objRef}
      readOnly={readOnly}
      deleted={false}
      onEdit={() => {}}
      onDelete={() => {}}
      onLogs={() => {}}
      onShell={() => {}}
    />
  )

  it('requests the action for the object', async () => {
    await renderWithSpar(bar(NODE, false))
    expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Drain…' }))
    expect(useActionRequest.getState().request).toMatchObject({ action: 'drain', targets: [NODE] })
  })

  it('disables every action with the reason on a read-only cluster', async () => {
    await renderWithSpar(bar(DEPLOY, true))
    for (const name of ['Scale…', 'Restart', 'Pause rollout', 'Resume rollout', 'Undo rollout…']) {
      const b = screen.getByRole('button', { name })
      expect(b).toBeDisabled()
      expect(b.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
  })
})

describe('table row menu and bulk selection', () => {
  fakeLayout()
  const row = (name: string): Row => ({
    key: `c1/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'ml',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  })
  const state = applyEvent(EMPTY_ROWS, {
    type: 'snapshot',
    subId: 's',
    columns: [{ name: 'Name', type: 'string' }],
    rows: [row('api'), row('web')],
  })
  const table = async (tags: Partial<ClusterInfo['tags']> = {}) => {
    const r = await renderWithSpar(
      <ResourceTable paneId="pane-1" state={state} onSelect={() => {}} readOnly={tags.readOnly} />,
      cluster(tags),
    )
    act(() => usePanes.getState().update('pane-1', { gvr: DEPLOYMENTS }))
    return r
  }
  const rightClick = () => fireEvent.contextMenu(screen.getAllByTestId('resource-row')[0])

  it('right-clicking a row offers the type actions for that object', async () => {
    await table()
    rightClick()
    const menu = await screen.findByRole('menu')
    await userEvent.click(within(menu).getByRole('menuitem', { name: 'Undo rollout…' }))
    expect(useActionRequest.getState().request).toMatchObject({ action: 'undo', targets: [DEPLOY] })
  })

  it('row menu items are disabled with the reason on a read-only cluster', async () => {
    await table({ readOnly: true })
    rightClick()
    const menu = await screen.findByRole('menu')
    expect(menu).toHaveTextContent(READ_ONLY_TOOLTIP)
    for (const item of within(menu).getAllByRole('menuitem')) {
      // Reading logs stays possible on a read-only cluster.
      if (item.textContent === 'Logs (all pods)') expect(item).not.toHaveAttribute('aria-disabled')
      else expect(item).toHaveAttribute('aria-disabled', 'true')
    }
  })

  it('offers bulk restart for the checked rows', async () => {
    await table()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    await userEvent.click(screen.getByRole('button', { name: 'Restart selected (2)' }))
    const request = useActionRequest.getState().request!
    expect(request.action).toBe('restart')
    expect(request.targets.map((r) => r.name)).toEqual(['api', 'web'])
    expect(screen.queryByRole('button', { name: /Undo rollout.*selected/ })).toBeNull()
  })
})

describe('actions without input', () => {
  it('shows a failure inline and retries only what failed', async () => {
    let fail = true
    const { t } = await open('restart', [DEPLOY, { ...DEPLOY, name: 'web' }], {
      Rollout: async (r) => {
        if (r.name === 'web' && fail) throw JSON.stringify({ code: 'forbidden', message: 'denied' })
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Restart' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('c1: ml/web: denied')
    fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry 1 failed' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(callsOf(t, 'Rollout').map((c) => [(c[0] as ObjectRef).name, c[1], c[2]])).toEqual([
      ['api', 'restart', 0],
      ['web', 'restart', 0],
      ['web', 'restart', 0],
    ])
  })

  it('stays silent when the backend confirmation is cancelled', async () => {
    const { t } = await open('suspend', [CRON], {
      SuspendCronJob: async () => {
        throw JSON.stringify({ code: 'forbidden', message: 'cancelled by user' })
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Suspend' }))
    await waitFor(() => expect(screen.getByRole('button', { name: 'Suspend' })).toBeEnabled())
    expect(callsOf(t, 'SuspendCronJob')).toEqual([[CRON, true]])
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('names the Job a trigger created', async () => {
    await open('trigger', [CRON], { TriggerCronJob: async () => 'nightly-manual-1' })
    await userEvent.click(screen.getByRole('button', { name: 'Trigger now' }))
    expect(await screen.findByRole('status')).toHaveTextContent('nightly-manual-1')
  })

  it('names what a bulk action skips as read-only and counts only what it runs', async () => {
    const other = { ...DEPLOY, cluster: 'c2' }
    const { t } = await open('restart', [DEPLOY, { ...DEPLOY, name: 'web' }, other], {
      ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2', { tags: { production: false, readOnly: true } })],
      Rollout: async () => {},
    })
    const dialog = screen.getByRole('dialog')
    expect(dialog).toHaveTextContent('Restart: 2 objects?')
    expect(dialog).toHaveTextContent('c1: ml/api, c1: ml/web')
    expect(screen.getByRole('note')).toHaveTextContent('Read-only, not restarted: c2: ml/api')
    await userEvent.click(screen.getByRole('button', { name: 'Restart' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(callsOf(t, 'Rollout').map((c) => (c[0] as ObjectRef).cluster)).toEqual(['c1', 'c1'])
  })

  it('cannot be confirmed on a read-only cluster', async () => {
    await open('cordon', [NODE], cluster({ readOnly: true }))
    expect(screen.getByRole('button', { name: 'Cordon' })).toBeDisabled()
  })
})

describe('Scale dialog', () => {
  const handlers = (over: MemoryHandlers, t: () => MemoryTransport): MemoryHandlers => ({
    SubscribeObject: async () => {
      t().emit({ type: 'object', subId: 'obj-1', object: { spec: { replicas: 3 } } })
      return 'obj-1'
    },
    Scale: async () => {},
    ...over,
  })
  const scale = async (over: MemoryHandlers = {}) => {
    let t!: MemoryTransport
    const r = await renderWithSpar(<WorkloadActionHost />, handlers(over, () => t))
    t = r.t
    await act(() => r.clusters.getState().connect('c1'))
    act(() => useActionRequest.getState().open('scale', [DEPLOY]))
    const input = screen.getByRole('spinbutton', { name: /Replicas/ })
    await waitFor(() => expect(input).toHaveValue(3))
    return { ...r, input }
  }

  it('starts at the current replicas and scales without a token', async () => {
    const { t, input } = await scale()
    expect(screen.getByRole('dialog')).toHaveTextContent('currently 3')
    await userEvent.clear(input)
    expect(screen.getByRole('button', { name: 'Scale' })).toBeDisabled()
    await userEvent.type(input, '5')
    await userEvent.click(screen.getByRole('button', { name: 'Scale' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(callsOf(t, 'Scale')).toEqual([[DEPLOY, 5, { confirm: '' }]])
  })

  it('needs the typed name to scale to 0 on production', async () => {
    const { t, input } = await scale(cluster({ production: true }))
    await userEvent.clear(input)
    await userEvent.type(input, '0')
    const button = screen.getByRole('button', { name: 'Scale' })
    expect(button).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Type api to confirm' }), 'api')
    await userEvent.click(button)
    await waitFor(() => expect(callsOf(t, 'Scale')).toEqual([[DEPLOY, 0, { confirm: 'api' }]]))
  })

  it('shows a failure inline', async () => {
    await scale({
      Scale: async () => {
        throw JSON.stringify({ code: 'conflict', message: 'changed meanwhile' })
      },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Scale' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('changed meanwhile')
  })
})

describe('Undo dialog', () => {
  const rev = (revision: number, current = false) => ({
    revision,
    changeCause: `release ${revision}`,
    image: [`app:${revision}`],
    createdAt: '2026-10-20T00:00:00Z',
    current,
  })

  it('defaults to the previous revision and rolls back to the picked one', async () => {
    const { t } = await open('undo', [DEPLOY], {
      RolloutHistory: async () => [rev(1), rev(3, true), rev(2)],
      Rollout: async () => {},
    })
    expect(await screen.findByRole('radio', { name: /Revision 2/ })).toBeChecked()
    expect(screen.getByRole('radio', { name: /Revision 3 \(current\)/ })).toBeDisabled()
    expect(screen.getByRole('dialog')).toHaveTextContent('release 1')
    expect(screen.getByRole('dialog')).toHaveTextContent('app:1')
    await userEvent.click(screen.getByRole('radio', { name: /Revision 1/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Roll back' }))
    await waitFor(() => expect(callsOf(t, 'Rollout')).toEqual([[DEPLOY, 'undo', 1]]))
  })

  it('cannot roll back without an earlier revision', async () => {
    await open('undo', [DEPLOY], { RolloutHistory: async () => [rev(1, true)] })
    expect(await screen.findByText('There is no earlier revision to roll back to.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Roll back' })).toBeDisabled()
  })
})

describe('Drain dialog and dock', () => {
  const plan = (opts: DrainOptions): DrainPlan => ({
    evict: [{ namespace: 'ml', name: 'web-1', owner: 'ReplicaSet/web', reason: '', retryable: false }],
    blocked: [
      { namespace: 'ml', name: 'db-0', owner: 'StatefulSet/db', reason: 'disruption budget', pdb: 'db-pdb', retryable: true },
      ...(opts.force ? [] : [{ namespace: 'ml', name: 'solo', owner: '', reason: 'no controller', retryable: false }]),
    ],
    warnings: null,
  })
  const handlers: MemoryHandlers = {
    DrainPreview: async (_r, o) => plan(o),
    Drain: async () => 'drain-1',
    CloseSession: async () => {},
  }

  /** The options that clear the blocker without a PDB. */
  const checkForce = () => userEvent.click(screen.getByRole('checkbox', { name: /Force/ }))
  const startable = () => waitFor(() => expect(screen.getByRole('button', { name: 'Drain' })).toBeEnabled())

  it('previews with kubectl defaults and refreshes when options change', async () => {
    const { t } = await open('drain', [NODE], handlers)
    const blocked = await screen.findByRole('region', { name: 'Blocked' })
    expect(blocked).toHaveTextContent('ml/db-0 · StatefulSet/db · disruption budget · PDB db-pdb')
    expect(blocked).toHaveTextContent('ml/solo · no controller')
    // An unmanaged pod would fail the drain.
    expect(screen.getByRole('button', { name: 'Drain' })).toBeDisabled()
    expect(screen.getByRole('region', { name: 'To evict' })).toHaveTextContent('ml/web-1')
    await checkForce()
    // A PDB blocker alone does not stop it.
    await startable()
    expect(screen.getByRole('region', { name: 'Blocked' })).not.toHaveTextContent('ml/solo')
    expect(callsOf(t, 'DrainPreview').map((c) => (c[1] as DrainOptions).force)).toEqual([false, true])
  })

  it('cannot start when a blocker with a PDB is fatal', async () => {
    await open('drain', [NODE], {
      DrainPreview: async () => ({
        evict: null,
        blocked: [{ namespace: 'ml', name: 'db-0', owner: '', reason: 'more than one PDB', pdb: 'a', retryable: false }],
        warnings: null,
      }),
    })
    await screen.findByRole('region', { name: 'Blocked' })
    expect(screen.getByRole('button', { name: 'Drain' })).toBeDisabled()
  })

  it('starts with the chosen options and follows progress in the dock', async () => {
    const { t, dock } = await open('drain', [NODE], handlers)
    await screen.findByRole('region', { name: 'To evict' })
    await checkForce()
    await startable()
    await userEvent.type(screen.getByRole('spinbutton', { name: /Grace period/ }), '10')
    await userEvent.click(screen.getByRole('button', { name: 'Drain' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(callsOf(t, 'Drain')).toEqual([
      [
        NODE,
        {
          ignoreDaemonSets: true,
          deleteEmptyDirData: false,
          force: true,
          disableEviction: false,
          gracePeriodSeconds: 10,
          timeoutSeconds: 300,
          confirm: '',
        },
      ],
    ])
    act(() => t.emit({ type: 'session-data', sessionId: 'drain-1', lines: ['evicting ml/web-1', 'evicted ml/web-1'] }))
    expect(screen.getByRole('log', { name: 'Drain of n1' })).toHaveTextContent('evicted ml/web-1')
    expect(screen.getByRole('status')).toHaveTextContent('Draining…')
    // A drain cannot be resumed, so it is not saved with the layout.
    expect(dock.getState().serialize().tabs).toEqual([])
  })

  /** Open the dialog with the options that allow a drain. */
  const ready = async (over: MemoryHandlers = {}) => {
    const r = await open('drain', [NODE], { ...handlers, Cordon: async () => {}, ...over })
    await screen.findByRole('region', { name: 'To evict' })
    await checkForce()
    await startable()
    return r
  }
  const start = () => userEvent.click(screen.getByRole('button', { name: 'Drain' }))

  it('sends each pod its own grace period when blank, and the default timeout', async () => {
    const { t } = await ready()
    await userEvent.clear(screen.getByRole('spinbutton', { name: /Timeout/ }))
    await start()
    await waitFor(() => expect(callsOf(t, 'Drain')).toHaveLength(1))
    expect(callsOf(t, 'Drain')[0][1]).toMatchObject({ gracePeriodSeconds: -1, timeoutSeconds: 300 })
  })

  it('refuses a timeout of 0', async () => {
    await ready()
    const timeout = screen.getByRole('spinbutton', { name: /Timeout/ })
    await userEvent.clear(timeout)
    await userEvent.type(timeout, '0')
    expect(screen.getByRole('button', { name: 'Drain' })).toBeDisabled()
  })

  it('reloads the preview on Refresh and after a failed start', async () => {
    const { t } = await ready({
      Drain: async () => {
        throw JSON.stringify({ code: 'unreachable', message: 'no route' })
      },
    })
    const previews = () => callsOf(t, 'DrainPreview').length
    const before = previews()
    await userEvent.click(screen.getByRole('button', { name: 'Refresh preview' }))
    await waitFor(() => expect(previews()).toBe(before + 1))
    await startable()
    await start()
    expect(await screen.findByRole('alert')).toHaveTextContent('no route')
    await waitFor(() => expect(previews()).toBe(before + 2))
  })

  const drained: SparEvent = { type: 'session-data', sessionId: 'drain-1', lines: ['drained'] }
  const closed: SparEvent = { type: 'session-closed', sessionId: 'drain-1' }
  const failed: SparEvent = { ...closed, error: { code: 'internal', message: 'timed out' } }

  it.each([
    ['success', [drained, closed], 'Completed', false],
    ['a failure', [failed], 'Failed: timed out (node stays cordoned)', true],
    ['the backend stopping it', [closed], 'Stopped (cluster disconnected or set read-only) (node stays cordoned)', true],
  ])('shows the outcome of %s', async (_name, events, text, uncordon) => {
    const { t } = await ready()
    await start()
    await screen.findByRole('button', { name: 'Cancel drain' })
    act(() => events.forEach((e) => t.emit(e)))
    expect(screen.getByRole('status')).toHaveTextContent(text)
    expect(screen.queryByRole('button', { name: 'Cancel drain' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Uncordon' }) !== null).toBe(uncordon)
  })

  it('Cancel closes the session and offers Uncordon', async () => {
    const { t } = await ready()
    await start()
    await userEvent.click(await screen.findByRole('button', { name: 'Cancel drain' }))
    expect(callsOf(t, 'CloseSession')).toEqual([['drain-1']])
    expect(screen.getByRole('status')).toHaveTextContent('Cancelled (node stays cordoned)')
    await userEvent.click(screen.getByRole('button', { name: 'Uncordon' }))
    await userEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Uncordon' }))
    await waitFor(() => expect(callsOf(t, 'Cordon')).toEqual([[NODE, false]]))
  })

  it('offers no Uncordon once the cluster is read-only', async () => {
    const { t } = await ready()
    await start()
    await screen.findByRole('button', { name: 'Cancel drain' })
    act(() => {
      t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { tags: { production: false, readOnly: true } }) })
      t.emit(closed)
    })
    expect(screen.getByRole('status')).toHaveTextContent('Stopped')
    expect(screen.queryByRole('button', { name: 'Uncordon' })).toBeNull()
  })

  it('needs the typed node name on production', async () => {
    const { t } = await open('drain', [NODE], { ...handlers, ...cluster({ production: true }) })
    await screen.findByRole('region', { name: 'To evict' })
    await checkForce()
    const button = screen.getByRole('button', { name: 'Drain' })
    expect(button).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Type n1 to confirm' }), 'n1')
    await userEvent.click(button)
    await waitFor(() => expect((callsOf(t, 'Drain')[0][1] as DrainOptions).confirm).toBe('n1'))
  })

  it('cannot start without a preview', async () => {
    await open('drain', [NODE], {
      DrainPreview: async () => {
        throw JSON.stringify({ code: 'forbidden', message: 'cannot list pods' })
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('cannot list pods')
    expect(screen.getByRole('button', { name: 'Drain' })).toBeDisabled()
  })
})
