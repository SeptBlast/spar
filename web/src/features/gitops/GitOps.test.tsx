import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement } from 'react'
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { PaneView } from '@/app/Workspace'
import { useActionRequest } from '@/features/actions/actionStore'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { actionsFor, type WorkloadAction } from '@/features/actions/workloadActions'
import { WorkloadActionHost } from '@/features/actions/WorkloadActionHost'
import { DetailActions } from '@/features/details/overviews/DetailActions'
import { overviewFor } from '@/features/details/overviews/registry'
import { buildNav, findNode, type NavNode } from '@/features/nav/navModel'
import { CommandPalette } from '@/features/palette/CommandPalette'
import { buildCommands, type CommandContext } from '@/features/palette/commands'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { usePanes } from '@/state/panes'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { loadWorkspace, saveWorkspace, snapshotWorkspace } from '@/state/workspace'
import { createMemoryTransport } from '@/transport/memory'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore } from '@/features/dock/dockStore'
import { SparError } from '@/transport/transport'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { ClusterInfo, DriftItem, GitOpsDrift, ObjectRef, ResourceType } from '@/transport/types'
import { DriftView } from './DriftView'
import { isLocalDestination } from './kinds'

const rt = (group: string, resource: string, kind: string, version = 'v1', category = 'Custom Resources'): ResourceType => ({
  gvr: { group, version, resource },
  kind,
  namespaced: true,
  verbs: ['list', 'watch'],
  category,
  columns: [],
})

const APPS = rt('argoproj.io', 'applications', 'Application', 'v1alpha1')
const KS = rt('kustomize.toolkit.fluxcd.io', 'kustomizations', 'Kustomization')
const HR = rt('helm.toolkit.fluxcd.io', 'helmreleases', 'HelmRelease', 'v2beta2')
const TYPES = [APPS, KS, HR, rt('apps', 'deployments', 'Deployment', 'v1', 'Workloads')]

const APP: ObjectRef = { cluster: 'c1', gvr: APPS.gvr, namespace: 'argocd', name: 'web' }
const KSREF: ObjectRef = { cluster: 'c1', gvr: KS.gvr, namespace: 'flux-system', name: 'apps' }

beforeEach(() => useActionRequest.setState({ request: null }))

const tagged = (tags: Partial<ClusterInfo['tags']>): MemoryHandlers => ({
  ListClusters: async () => [clusterInfo('c1', { tags: { production: false, readOnly: false, ...tags } })],
  ListResourceTypes: async () => TYPES,
})

const callsOf = (t: MemoryTransport, m: string) => t.calls.filter((c) => c[0] === m).map((c) => c.slice(1))

/** The palette over one connected cluster. */
async function palette(types: ResourceType[]) {
  const nop = () => {}
  const r = await renderWithSpar(
    <CommandPalette open onOpenChange={nop} onToggleDebug={nop} onOpenSettings={nop} onCompare={nop} onCompareWith={nop} />,
    { ...tagged({}), ListResourceTypes: async () => types },
  )
  await act(() => r.clusters.getState().connect('c1'))
  await screen.findByRole('option', { name: /Deployment/ })
  return r
}

describe('palette', () => {
  // cmdk scrolls the active item into view; jsdom has no layout.
  beforeAll(() => {
    Element.prototype.scrollIntoView = () => {}
  })
  afterAll(() => {
    delete (Element.prototype as Partial<Element>).scrollIntoView
  })

  it('offers the drift list only on a cluster with Argo CD or Flux', async () => {
    const without = await palette([rt('apps', 'deployments', 'Deployment', 'v1', 'Workloads')])
    expect(screen.queryByRole('option', { name: /GitOps drift/ })).toBeNull()
    without.unmount()
    await palette(TYPES)
    await userEvent.click(screen.getByRole('option', { name: /GitOps drift/ }))
    expect(usePanes.getState().panes[0].view).toBe('gitops-drift')
  })
})

describe('navigation', () => {
  const labels = (nodes: NavNode[] | undefined) => nodes?.map((n) => n.label)
  const children = (nodes: NavNode[], id: string) => {
    const n = findNode(nodes, id)
    return n?.kind === 'folder' ? n.children : undefined
  }

  it('has no GitOps folder without the CRDs', () => {
    const nav = buildNav([rt('argoproj.io', 'rollouts', 'Rollout'), rt('apps', 'deployments', 'Deployment')])
    expect(findNode(nav, 'gitops')).toBeUndefined()
  })

  it('lists served kinds under GitOps and not under Custom Resources', () => {
    const nav = buildNav([...TYPES, rt('argoproj.io', 'appprojects', 'AppProject', 'v1alpha1')])
    expect(labels(children(nav, 'gitops'))).toEqual(['Drift', 'Argo CD', 'Flux'])
    expect(labels(children(nav, 'gitops/argo'))).toEqual(['Applications'])
    expect(labels(children(nav, 'gitops/flux'))).toEqual(['Kustomizations', 'HelmReleases'])
    expect(labels(children(nav, 'custom'))).toEqual(['argoproj.io'])
    expect(labels(children(nav, 'custom/argoproj.io'))).toEqual(['AppProject'])
  })

  it('omits a tool the cluster lacks', () => {
    expect(labels(children(buildNav([KS]), 'gitops'))).toEqual(['Drift', 'Flux'])
  })

  it('offers the drift view in the palette only when given', () => {
    const run = vi.fn()
    const ctx: CommandContext = {
      clusters: [],
      types: [],
      gvr: null,
      rows: [],
      selection: null,
      readOnly: false,
      theme: 'dark',
      run: {
        activate: vi.fn(),
        goToType: vi.fn(),
        select: vi.fn(),
        action: vi.fn(),
        setTheme: vi.fn(),
        toggleDock: vi.fn(),
        toggleDebug: vi.fn(),
      },
    }
    expect(buildCommands(ctx).find((c) => c.id === 'view:gitops-drift')).toBeUndefined()
    buildCommands({ ...ctx, run: { ...ctx.run, gitopsDrift: run } })
      .find((c) => c.id === 'view:gitops-drift')!
      .run()
    expect(run).toHaveBeenCalled()
  })

  it('keeps a drift pane across restarts', () => {
    usePanes.getState().update('pane-1', { cluster: 'c1', view: 'gitops-drift' })
    const t = createMemoryTransport()
    saveWorkspace(localStorage, snapshotWorkspace(createDockStore(t, createClusterStore(t))))
    expect(loadWorkspace(localStorage)?.panes[0].view).toBe('gitops-drift')
  })
})

describe('actions', () => {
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

  it('lists each tool its own actions', () => {
    expect(actionsFor(APPS.gvr)).toEqual(['argo-sync', 'argo-refresh', 'argo-hard-refresh'])
    expect(actionsFor(HR.gvr)).toEqual(['flux-reconcile', 'flux-reset', 'flux-suspend', 'flux-resume'])
    expect(actionsFor(KS.gvr)).toEqual(['flux-reconcile', 'flux-suspend', 'flux-resume'])
    expect(actionsFor({ group: 'argoproj.io', version: 'v1alpha1', resource: 'applicationsets' })).toEqual([])
  })

  it.each([
    [APP, ['Sync…', 'Refresh', 'Hard refresh']],
    [KSREF, ['Reconcile now', 'Suspend reconciliation', 'Resume reconciliation']],
  ])('disables them on a read-only cluster (%o)', async (ref, names) => {
    await renderWithSpar(bar(ref, true))
    for (const name of names) {
      const b = screen.getByRole('button', { name })
      expect(b).toBeDisabled()
      expect(b.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
  })

  async function open(action: WorkloadAction, targets: ObjectRef[], handlers: MemoryHandlers) {
    const r = await renderWithSpar(<WorkloadActionHost />, handlers)
    await act(() => r.clusters.getState().connect('c1'))
    act(() => useActionRequest.getState().open(action, targets))
    return r
  }

  it.each([
    ['argo-refresh', APP, 'Refresh', 'ArgoRefresh', [APP, false]],
    ['argo-hard-refresh', APP, 'Hard refresh', 'ArgoRefresh', [APP, true]],
    ['flux-reconcile', KSREF, 'Reconcile now', 'FluxReconcile', [KSREF, false]],
    ['flux-reset', KSREF, 'Reconcile and reset retries', 'FluxReconcile', [KSREF, true]],
    ['flux-suspend', KSREF, 'Suspend reconciliation', 'FluxSuspend', [KSREF, true]],
    ['flux-resume', KSREF, 'Resume reconciliation', 'FluxSuspend', [KSREF, false]],
  ] as const)('%s calls the backend after confirmation', async (action, ref, button, method, args) => {
    const { t } = await open(action, [ref], { [method]: async () => {} })
    await userEvent.click(screen.getByRole('button', { name: button }))
    await waitFor(() => expect(callsOf(t, method)).toEqual([args]))
  })

  const appObject = (spec: Record<string, unknown>) => (t: () => MemoryTransport): MemoryHandlers['SubscribeObject'] =>
    async () => {
      t().emit({ type: 'object', subId: 'obj-1', object: { spec } })
      return 'obj-1'
    }

  async function sync(tags: Partial<ClusterInfo['tags']>, over: MemoryHandlers = {}, spec: Record<string, unknown> = {}) {
    let t!: MemoryTransport
    const r = await renderWithSpar(<WorkloadActionHost />, {
      ...tagged(tags),
      ConnectCluster: async () => {},
      SubscribeObject: appObject(spec)(() => t),
      ArgoSync: async () => {},
      ...over,
    })
    t = r.t
    await act(() => r.clusters.getState().connect('c1'))
    act(() => useActionRequest.getState().open('argo-sync', [APP]))
    return r
  }
  const confirm = () => screen.getByRole('button', { name: 'Sync' })
  const prune = () => screen.getByRole('checkbox', { name: /Prune/ })
  const dryRun = () => screen.getByRole('checkbox', { name: /Dry run/ })

  it('Sync sends the revision, prune and dry run', async () => {
    const { t } = await sync({}, {}, { source: { targetRevision: 'main' } })
    await userEvent.type(await screen.findByPlaceholderText('Target revision (main)'), ' v2 ')
    await userEvent.click(prune())
    await userEvent.click(dryRun())
    await userEvent.click(confirm())
    await waitFor(() =>
      expect(callsOf(t, 'ArgoSync')).toEqual([[APP, { revision: 'v2', prune: true, dryRun: true, confirm: '' }]]),
    )
  })

  it('a pruning sync on production needs the name typed; others do not', async () => {
    const { t } = await sync({ production: true })
    expect(confirm()).toBeEnabled()
    await userEvent.click(prune())
    expect(confirm()).toBeDisabled()
    await userEvent.click(dryRun())
    expect(confirm()).toBeEnabled()
    await userEvent.click(dryRun())
    await userEvent.type(screen.getByRole('textbox', { name: 'Type web to confirm' }), 'web')
    await userEvent.click(confirm())
    await waitFor(() =>
      expect(callsOf(t, 'ArgoSync')).toEqual([[APP, { revision: '', prune: true, dryRun: false, confirm: 'web' }]]),
    )
  })

  it('shows a running operation as the error and stays open', async () => {
    await sync({}, {
      ArgoSync: async () => {
        throw new SparError('conflict', 'another operation is already in progress')
      },
    })
    await userEvent.click(confirm())
    expect(await screen.findByRole('alert')).toHaveTextContent('another operation is already in progress')
    expect(confirm()).toBeInTheDocument()
  })

  it('offers no revision for an application with several sources, and is disabled when read-only', async () => {
    await sync({ readOnly: true }, {}, { sources: [{ repoURL: 'a' }] })
    await waitFor(() => expect(screen.queryByText('Revision')).toBeNull())
    expect(confirm()).toBeDisabled()
  })

  describe('table', () => {
    fakeLayout()
    const columns = ['Name', 'Namespace', 'Ready', 'Revision', 'Suspended'].map((name) => ({ name, type: 'string' }))
    const state = applyEvent(EMPTY_ROWS, {
      type: 'snapshot',
      subId: 's',
      columns,
      rows: ['apps', 'infra'].map((name) => ({
        key: `c1/${name}`,
        uid: name,
        cluster: 'c1',
        namespace: 'flux-system',
        name,
        resourceVersion: '1',
        cells: ['False', 'main@sha1:0123456789ab', 'Yes'],
        status: 'error',
        createdAt: '2026-10-20T00:00:00Z',
        labels: {},
      })),
    })

    it('shows the Flux columns and offers bulk reconcile, suspend and resume', async () => {
      await renderWithSpar(<ResourceTable paneId="pane-1" state={state} onSelect={() => {}} />, tagged({}))
      act(() => usePanes.getState().update('pane-1', { gvr: KS.gvr }))
      expect(screen.getAllByText('main@sha1:0123456789ab')).toHaveLength(2)
      expect(screen.getByRole('columnheader', { name: /Suspended/ })).toBeInTheDocument()
      await userEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
      await userEvent.click(screen.getByRole('button', { name: 'Reconcile now selected (2)' }))
      expect(useActionRequest.getState().request).toMatchObject({ action: 'flux-reconcile' })
      expect(useActionRequest.getState().request?.targets).toHaveLength(2)
      expect(screen.getByRole('button', { name: 'Suspend reconciliation selected (2)' })).toBeEnabled()
      expect(screen.getByRole('button', { name: 'Resume reconciliation selected (2)' })).toBeEnabled()
    })
  })
})

async function show(objRef: ObjectRef, object: Record<string, unknown>, handlers: MemoryHandlers = tagged({})) {
  const Comp = overviewFor(objRef)!
  const r = await renderWithSpar(createElement(Comp, { paneId: 'pane-1', objRef, object, onSelect: vi.fn() }), handlers)
  return r
}

const application = (destination: Record<string, string>) => ({
  kind: 'Application',
  metadata: { name: 'web' },
  spec: { destination },
  status: {
    sync: { status: 'OutOfSync' },
    health: { status: 'Degraded' },
    operationState: { phase: 'Failed', message: 'one object failed to apply' },
    resources: [
      { version: 'v1', group: 'apps', kind: 'Deployment', name: 'api', status: 'OutOfSync', health: { status: 'Degraded', message: 'crash loop' } },
      { version: 'v1', kind: 'Widget', namespace: 'prod', name: 'w', status: 'Synced', requiresPruning: true },
    ],
  },
})

describe('Application detail', () => {
  it('shows the resource tree and links objects of this cluster', async () => {
    await show(APP, application({ server: 'https://c1.example:6443', namespace: 'prod' }))
    const tree = await screen.findByRole('list', { name: 'Resources' })
    expect(within(tree).getByRole('list', { name: 'Deployment.apps' })).toHaveTextContent('OutOfSync')
    expect(tree).toHaveTextContent('crash loop')
    expect(tree).toHaveTextContent('Requires pruning')
    expect(screen.getByText('one object failed to apply')).toBeInTheDocument()
    // An unserved kind has no link.
    expect(within(tree).queryByRole('button', { name: 'prod/w' })).toBeNull()
    await userEvent.click(await within(tree).findByRole('button', { name: 'api' }))
    expect(usePanes.getState().panes[0].selection).toEqual({
      cluster: 'c1',
      gvr: { group: 'apps', version: 'v1', resource: 'deployments' },
      namespace: 'prod',
      name: 'api',
    })
  })

  it('does not link objects deployed to another cluster', async () => {
    await show(APP, application({ name: 'staging', namespace: 'prod' }))
    const tree = await screen.findByRole('list', { name: 'Resources' })
    await act(async () => {})
    expect(within(tree).queryByRole('button')).toBeNull()
    expect(screen.getByText(/Deploys to staging, namespace prod/)).toBeInTheDocument()
  })

  it('says when nothing is managed', async () => {
    await show(APP, { kind: 'Application', spec: {}, status: {} })
    expect(screen.getByText('No managed resources reported.')).toBeInTheDocument()
  })

  it('knows which destinations are this cluster', () => {
    expect(isLocalDestination({ server: 'https://kubernetes.default.svc' }, undefined)).toBe(true)
    expect(isLocalDestination({ name: 'in-cluster' }, undefined)).toBe(true)
    expect(isLocalDestination({ server: 'https://other' }, 'https://c1')).toBe(false)
    expect(isLocalDestination({}, 'https://c1')).toBe(false)
  })

  it('an ApplicationSet lists what it generated', async () => {
    const ref = { ...APP, gvr: { ...APPS.gvr, resource: 'applicationsets' } }
    await show(ref, {
      kind: 'ApplicationSet',
      status: { resources: [{ group: 'argoproj.io', version: 'v1alpha1', kind: 'Application', name: 'web-eu', status: 'Synced' }] },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'web-eu' }))
    expect(usePanes.getState().panes[0].selection).toMatchObject({ gvr: APPS.gvr, namespace: 'argocd', name: 'web-eu' })
  })

  it.each([
    [{ status: 'True' }, ['Ready']],
    [{ status: 'False', message: 'build failed' }, ['Not ready', 'build failed', 'Suspended', 'Stalled']],
    [{ status: 'Unknown' }, ['Reconciling']],
  ])('a Flux object shows its state (%o)', async (ready, texts) => {
    const bad = ready.status === 'False'
    await show(KSREF, {
      kind: 'Kustomization',
      spec: { suspend: bad },
      status: { conditions: [{ type: 'Ready', ...ready }, ...(bad ? [{ type: 'Stalled', status: 'True' }] : [])] },
    })
    for (const text of texts) expect(screen.getAllByText(text).length).toBeGreaterThan(0)
  })
})

const item = (over: Partial<DriftItem>): DriftItem => ({
  ref: APP,
  kind: 'Application',
  message: '',
  sync: '',
  health: '',
  destination: { server: '', name: '', namespace: '' },
  resources: [],
  ready: '',
  stalled: false,
  suspended: false,
  ...over,
})

describe('drift view', () => {
  const drift: GitOpsDrift = {
    items: [
      item({
        sync: 'OutOfSync',
        health: 'Degraded',
        message: 'deployment is degraded',
        destination: { server: 'https://kubernetes.default.svc', name: '', namespace: 'prod' },
        resources: [
          { group: 'apps', version: 'v1', kind: 'Deployment', namespace: 'prod', name: 'api', sync: 'OutOfSync', health: '', message: '' },
        ],
      }),
      item({ ref: KSREF, kind: 'Kustomization', ready: 'False', stalled: true, suspended: true, message: 'build failed' }),
    ],
    errors: ['HelmRelease: forbidden'],
  }

  async function view(handlers: MemoryHandlers) {
    const r = await renderWithSpar(<PaneView paneId="pane-1" />, { ...tagged({}), ...handlers })
    await act(() => r.clusters.getState().connect('c1'))
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'gitops-drift' }))
    return r
  }

  it('lists drifted objects with their messages and links', async () => {
    const { t } = await view({ GitOpsDrift: async () => drift })
    const list = await screen.findByRole('list', { name: 'Drifted objects' })
    for (const text of ['deployment is degraded', 'build failed', 'Not ready', 'Stalled', 'Suspended', 'OutOfSync'])
      expect(list).toHaveTextContent(text)
    expect(screen.getByRole('note')).toHaveTextContent('HelmRelease: forbidden')
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(callsOf(t, 'GitOpsDrift')).toEqual([['c1'], ['c1']]))
    await userEvent.click(await screen.findByRole('button', { name: 'flux-system/apps' }))
    expect(usePanes.getState().panes[0]).toMatchObject({ view: 'resources', gvr: KS.gvr, selection: KSREF })
  })

  it('links resources only of applications deploying into this cluster', async () => {
    const [app] = drift.items!
    await view({
      GitOpsDrift: async () => ({
        items: [{ ...app, destination: { server: '', name: 'staging', namespace: 'prod' } }],
        errors: [],
      }),
    })
    const tree = await screen.findByRole('list', { name: 'Resources' })
    await act(async () => {})
    expect(within(tree).queryByRole('button')).toBeNull()
  })

  it('a resource in another namespace lifts the filter that would hide it', async () => {
    await view({ GitOpsDrift: async () => drift })
    const tree = await screen.findByRole('list', { name: 'Resources' })
    act(() => usePanes.getState().update('pane-1', { namespaces: ['argocd'] }))
    await userEvent.click(await within(tree).findByRole('button', { name: 'prod/api' }))
    expect(usePanes.getState().panes[0]).toMatchObject({ namespaces: [], selection: { namespace: 'prod' } })
  })

  it('keeps a namespace filter that already shows the target', async () => {
    await view({ GitOpsDrift: async () => drift })
    const link = await screen.findByRole('button', { name: 'flux-system/apps' })
    act(() => usePanes.getState().update('pane-1', { namespaces: ['flux-system'] }))
    await userEvent.click(link)
    expect(usePanes.getState().panes[0].namespaces).toEqual(['flux-system'])
  })

  it('reads nothing where neither tool is installed, until a refresh finds one', async () => {
    let types = [rt('apps', 'deployments', 'Deployment', 'v1', 'Workloads')]
    const { t } = await view({ ListResourceTypes: async () => types, GitOpsDrift: async () => ({ items: [], errors: [] }) })
    expect(await screen.findByText('Neither Argo CD nor Flux is installed on this cluster.')).toBeInTheDocument()
    expect(callsOf(t, 'GitOpsDrift')).toEqual([])
    types = TYPES
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(await screen.findByText('Nothing has drifted.')).toBeInTheDocument()
  })

  it('asks nothing of a cluster that is not connected', async () => {
    const { t } = await renderWithSpar(<DriftView paneId="pane-1" />, {
      ...tagged({}),
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      GitOpsDrift: async () => ({ items: [], errors: [] }),
    })
    await act(async () => {})
    expect(callsOf(t, 'ListResourceTypes')).toEqual([])
    expect(callsOf(t, 'GitOpsDrift')).toEqual([])
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeDisabled()
  })

  it('keeps the list on screen while the cluster is unreachable, without reading again', async () => {
    const { t } = await renderWithSpar(<DriftView paneId="pane-1" />, { ...tagged({}), GitOpsDrift: async () => drift })
    await screen.findByRole('list', { name: 'Drifted objects' })
    act(() => t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { state: 'unreachable' }) }))
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeDisabled()
    expect(screen.getByRole('list', { name: 'Drifted objects' })).toHaveTextContent('build failed')
    expect(callsOf(t, 'GitOpsDrift')).toHaveLength(1)
  })

  it('says when nothing drifted', async () => {
    await view({ GitOpsDrift: async () => ({ items: [], errors: [] }) })
    expect(await screen.findByText('Nothing has drifted.')).toBeInTheDocument()
  })

  it('shows why the list could not be read', async () => {
    await view({
      GitOpsDrift: async () => {
        throw new SparError('unreachable', 'cluster gone')
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('cluster gone')
  })
})
