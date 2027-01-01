import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { useAIThreads } from '@/features/ai/useAIThread'
import { PROD_SECRET_TOOLTIP, READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { useIntents } from '@/state/intents'
import { newPane, usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MemoryHandlers, MemoryTransport } from '@/transport/memory'
import type { GetOptions, KubeObject, ObjectRef, ResourceType } from '@/transport/types'
import { DetailPanel } from './DetailPanel'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const PODS = { group: '', version: 'v1', resource: 'pods' }
const SECRETS = { group: '', version: 'v1', resource: 'secrets' }
const RS = { group: 'apps', version: 'v1', resource: 'replicasets' }
const POD: ObjectRef = { cluster: 'c1', gvr: PODS, namespace: 'default', name: 'web' }

function podMap(rv: string): Record<string, unknown> {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: {
      name: 'web',
      namespace: 'default',
      uid: 'uid-web',
      resourceVersion: rv,
      creationTimestamp: '2026-10-20T00:00:00Z',
      labels: { app: 'web', tier: 'front' },
      annotations: { 'example.com/note': 'hello' },
      ownerReferences: [{ apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-rs', uid: 'uid-rs', controller: true }],
    },
    status: {
      conditions: [
        { type: 'Ready', status: 'False', reason: 'ContainersNotReady', message: 'containers with unready status: [app]' },
        { type: 'PodScheduled', status: 'True' },
      ],
    },
  }
}

/** A generic kind (no rich renderer): the fallback Overview. */
const CMS = { group: '', version: 'v1', resource: 'configmaps' }
const CM: ObjectRef = { cluster: 'c1', gvr: CMS, namespace: 'default', name: 'web' }
function cmMap(rv: string): Record<string, unknown> {
  const m = podMap(rv)
  const meta = m.metadata as Record<string, unknown>
  return {
    ...m,
    kind: 'ConfigMap',
    metadata: {
      ...meta,
      annotations: {
        ...(meta.annotations as Record<string, string>),
        'kubectl.kubernetes.io/last-applied-configuration': '{"kind":"ConfigMap","data":{"k":"v"}}',
      },
    },
  }
}

const podYaml = (rv: string, extra = '') => `apiVersion: v1\nkind: Pod\nmetadata:\n  name: web\n  resourceVersion: "${rv}"\n${extra}`
const kobj = (ref: ObjectRef, yaml: string, rv: string, kind = 'Pod'): KubeObject => ({ ref, yaml, resourceVersion: rv, kind })

const TYPES: ResourceType[] = [
  { gvr: PODS, kind: 'Pod', namespaced: true, verbs: [], category: 'Workloads', columns: [] },
  { gvr: RS, kind: 'ReplicaSet', namespaced: true, verbs: [], category: 'Workloads', columns: [] },
]

/** Handlers for one object: SubscribeObject emits the initial object before returning, like the hub. */
function objectHandlers(t: () => MemoryTransport, over: MemoryHandlers = {}, rv = '5'): MemoryHandlers {
  let seq = 0
  return {
    SubscribeObject: async (ref) => {
      const id = `obj-${++seq}`
      const object =
        ref.gvr.resource === 'secrets' ? secretMap(ref.name) : ref.gvr.resource === 'configmaps' ? cmMap(rv) : podMap(rv)
      t().emit({ type: 'object', subId: id, object })
      return id
    },
    Get: async (ref) => kobj(ref, podYaml(rv), rv),
    Events: async () => [],
    ListResourceTypes: async () => TYPES,
    ...over,
  }
}

async function open(
  handlers: (t: () => MemoryTransport) => MemoryHandlers,
  opts: { readOnly?: boolean; production?: boolean } = {},
) {
  let t!: MemoryTransport
  const r = await renderWithSpar(<DetailPanel paneId="pane-1" />, {
    ListClusters: async () => [
      clusterInfo('c1', { tags: { production: !!opts.production, readOnly: !!opts.readOnly } }),
    ],
    ...handlers(() => t),
  })
  t = r.t
  act(() => usePanes.getState().update('pane-1', { gvr: PODS, selection: POD }))
  return r
}

async function yamlTab() {
  await userEvent.click(await screen.findByRole('tab', { name: 'YAML' }))
  return screen.findByRole('textbox', { name: 'YAML editor' })
}

const lastSubId = (t: MemoryTransport) => {
  const subs = t.calls.filter((c) => c[0] === 'SubscribeObject')
  return `obj-${subs.length}`
}

describe('DetailPanel', () => {
  it('shows a hint when nothing is selected', async () => {
    await renderWithSpar(<DetailPanel paneId="pane-1" />)
    expect(screen.getByText(/Select an object/)).toBeInTheDocument()
  })

  it('shows deleted banner and disables Save on object-deleted', async () => {
    const { t } = await open((t) => objectHandlers(t))
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    expect(screen.getByRole('button', { name: 'Save' })).toBeEnabled()
    act(() => t.emit({ type: 'object-deleted', subId: lastSubId(t) }))
    expect(await screen.findByText('This object was deleted')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  })

  it('YamlEditor keeps local edits when server changes', async () => {
    const { t } = await open((t) => objectHandlers(t))
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    const mine = podYaml('5', 'mine: true\n')
    fireEvent.change(editor, { target: { value: mine } })
    act(() => t.emit({ type: 'object', subId: lastSubId(t), object: podMap('6') }))
    expect(await screen.findByText('Changed on server')).toBeInTheDocument()
    expect(editor).toHaveValue(mine)
    expect(t.calls.filter((c) => c[0] === 'Get')).toHaveLength(1)
  })

  it('reloads the YAML on a server change when there are no local edits', async () => {
    let rv = '5'
    const { t } = await open((t) => objectHandlers(t, { Get: async (ref) => kobj(ref, podYaml(rv), rv) }))
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    rv = '6'
    act(() => t.emit({ type: 'object', subId: lastSubId(t), object: podMap('6') }))
    await waitFor(() => expect(editor).toHaveValue(podYaml('6')))
    expect(screen.queryByText('Changed on server')).toBeNull()
  })

  it('Save applies with the base resourceVersion', async () => {
    const { t } = await open((t) => objectHandlers(t, { Apply: async (ref, yaml) => kobj(ref, yaml.replace('"5"', '"6"'), '6') }))
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(editor).toHaveValue(podYaml('6', 'x: 1\n')))
    expect(t.calls.filter((c) => c[0] === 'Apply')).toEqual([['Apply', POD, podYaml('5', 'x: 1\n'), '5']])
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('a Save the user cancels keeps the edit and shows no error', async () => {
    const { t } = await open((t) =>
      objectHandlers(t, {
        Apply: async () => {
          throw new SparError('forbidden', 'cancelled by user')
        },
      }),
    )
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    const save = screen.getByRole('button', { name: 'Save' })
    await userEvent.click(save)
    await waitFor(() => expect(save).toBeEnabled())
    expect(t.calls.filter((c) => c[0] === 'Apply')).toHaveLength(1)
    expect(screen.queryByRole('alert')).toBeNull()
    expect(screen.queryByText(/cancelled by user/)).toBeNull()
    expect(editor).toHaveValue(podYaml('5', 'x: 1\n'))
  })

  it('a conflict on Save opens the conflict diff; re-apply uses the latest version', async () => {
    let serverRV = '5'
    const { t } = await open((t) =>
      objectHandlers(t, {
        Get: async (ref) => kobj(ref, podYaml(serverRV), serverRV),
        Apply: async (ref, yaml, v) => {
          if (v !== serverRV) throw JSON.stringify({ code: 'conflict', message: 'the object has been modified' })
          return kobj(ref, yaml, '8')
        },
      }),
    )
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    const mine = podYaml('5', 'mine: true\n')
    fireEvent.change(editor, { target: { value: mine } })
    serverRV = '7'
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByTestId('diff-modified')).toHaveTextContent('resourceVersion: "7"')
    expect(within(dialog).getByTestId('diff-original')).toHaveTextContent('mine: true')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Re-apply mine on latest' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(t.calls.filter((c) => c[0] === 'Apply').map((c) => c[3])).toEqual(['5', '7'])
    expect(editor).toHaveValue(mine)
    expect(screen.getByRole('button', { name: 'Save' })).toBeDisabled()
  })

  it('read-only disables Save and Delete', async () => {
    await open((t) => objectHandlers(t), { readOnly: true })
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    for (const name of ['Save', 'Delete']) {
      const b = screen.getByRole('button', { name })
      expect(b).toBeDisabled()
      expect(b.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
  })

  it('delete on production asks for the object name', async () => {
    const { t } = await open((t) => objectHandlers(t, { Delete: async () => {} }), { production: true })
    await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    const dialog = await screen.findByRole('dialog')
    const confirm = within(dialog).getByRole('button', { name: 'Delete' })
    expect(confirm).toBeDisabled()
    await userEvent.type(within(dialog).getByRole('textbox', { name: 'Type web to confirm' }), 'web')
    await userEvent.click(confirm)
    await waitFor(() => expect(t.calls.filter((c) => c[0] === 'Delete')).toEqual([['Delete', POD, { confirm: 'web' }]]))
  })

  it('Overview shows labels, annotations, conditions and owner links that select the owner', async () => {
    await open((t) => objectHandlers(t))
    act(() => usePanes.getState().update('pane-1', { gvr: CMS, selection: CM }))
    expect(await screen.findByText('app=web')).toBeInTheDocument()
    expect(screen.getByText('tier=front')).toBeInTheDocument()
    expect(screen.getByText('example.com/note=hello')).toBeInTheDocument()
    const conditions = screen.getByRole('table', { name: 'Conditions' })
    expect(within(conditions).getByText('ContainersNotReady')).toBeInTheDocument()
    expect(within(conditions).getByText('containers with unready status: [app]')).toBeInTheDocument()
    expect(within(conditions).getAllByRole('row')).toHaveLength(3)
    await userEvent.click(await screen.findByRole('button', { name: 'ReplicaSet web-rs' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: RS, namespace: 'default', name: 'web-rs' })
  })

  it('the fallback Overview never shows the last-applied annotation, for any kind', async () => {
    await open((t) => objectHandlers(t))
    act(() => usePanes.getState().update('pane-1', { gvr: CMS, selection: CM }))
    expect(await screen.findByText('example.com/note=hello')).toBeInTheDocument()
    expect(screen.queryByText(/last-applied-configuration/)).toBeNull()
  })

  it('a Pod gets the rich Pod overview with the header actions', async () => {
    const { dock } = await open((t) => ({ ...objectHandlers(t), OpenLogs: async () => 's1' }))
    expect(await screen.findByRole('region', { name: 'Properties' })).toBeInTheDocument()
    expect(screen.getByRole('region', { name: 'Containers' })).toBeInTheDocument()
    expect(screen.queryByRole('table', { name: 'Conditions' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Logs' }))
    expect(dock.getState().tabs).toMatchObject([{ kind: 'logs', ref: POD, status: 'live' }])
  })

  it('mounts the YAML tab on its first visit only, then keeps it mounted', async () => {
    const { t } = await open((t) => objectHandlers(t))
    await screen.findByRole('region', { name: 'Properties' })
    await new Promise((r) => setTimeout(r, 20))
    expect(t.calls.filter((c) => c[0] === 'Get')).toHaveLength(0)
    expect(screen.queryByRole('textbox', { name: 'YAML editor' })).toBeNull()
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    await userEvent.click(screen.getByRole('tab', { name: 'Overview' }))
    await userEvent.click(screen.getByRole('tab', { name: 'YAML' }))
    expect(screen.getByRole('textbox', { name: 'YAML editor' })).toHaveValue(podYaml('5', 'x: 1\n'))
    expect(t.calls.filter((c) => c[0] === 'Get')).toHaveLength(1)
  })

  it('Edit switches to the YAML tab', async () => {
    await open((t) => objectHandlers(t))
    await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    expect(screen.getByRole('tab', { name: 'YAML' })).toHaveAttribute('aria-selected', 'true')
    expect(await screen.findByRole('textbox', { name: 'YAML editor' })).toBeInTheDocument()
  })

  it('the conflict dialog disables its actions when the object is deleted', async () => {
    let serverRV = '5'
    const { t } = await open((t) =>
      objectHandlers(t, {
        Get: async (ref) => kobj(ref, podYaml(serverRV), serverRV),
        Apply: async () => {
          throw JSON.stringify({ code: 'conflict', message: 'the object has been modified' })
        },
      }),
    )
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'mine: true\n') } })
    serverRV = '7'
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByTestId('diff-modified')
    act(() => t.emit({ type: 'object-deleted', subId: lastSubId(t) }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Re-apply mine on latest' })).toBeDisabled())
    expect(within(dialog).getByRole('button', { name: 'Discard mine' })).toBeDisabled()
    expect(within(dialog).getByRole('alert')).toHaveTextContent('The object was deleted')
  })

  it('Events tab lists the object events', async () => {
    await open((t) =>
      objectHandlers(t, {
        Events: async () => [
          { type: 'Warning', reason: 'BackOff', message: 'Back-off restarting failed container', source: 'kubelet', count: 4, lastSeen: '2026-10-20T00:00:00Z' },
        ],
      }),
    )
    await userEvent.click(await screen.findByRole('tab', { name: 'Events' }))
    expect(await screen.findByText('Back-off restarting failed container')).toBeInTheDocument()
    expect(screen.getByText('BackOff')).toBeInTheDocument()
  })

  it('close clears the selection', async () => {
    await open((t) => objectHandlers(t))
    await userEvent.click(await screen.findByRole('button', { name: 'Close details' }))
    expect(usePanes.getState().panes[0].selection).toBeNull()
  })

  it('unsubscribes the object when the selection changes', async () => {
    const { t } = await open((t) => objectHandlers(t))
    await screen.findByRole('button', { name: '2 Labels' })
    act(() => usePanes.getState().update('pane-1', { selection: { ...POD, name: 'other' } }))
    await waitFor(() => expect(t.calls).toContainEqual(['Unsubscribe', 'obj-1']))
  })
})

/** A visibility round-trip: a usable key would re-fetch on becoming visible. */
function hiddenToggle() {
  document.dispatchEvent(new Event('visibilitychange'))
}

const NODES = { group: '', version: 'v1', resource: 'nodes' }
const NODE: ObjectRef = { cluster: 'c1', gvr: NODES, namespace: '', name: 'l40s-1' }
const NODE_SUMMARY = {
  lines: [
    { name: 'cpu', capacity: '64', allocatable: '64', requested: '8', limits: '16', requestedFraction: 0.125 },
    { name: 'memory', capacity: '512Gi', allocatable: '500Gi', requested: '64Gi', limits: '64Gi', requestedFraction: 0.128 },
    { name: 'ephemeral-storage', capacity: '1Ti', allocatable: '1Ti', requested: '0', limits: '0', requestedFraction: 0 },
    { name: 'pods', capacity: '110', allocatable: '110', requested: '12', limits: '', requestedFraction: 0.11 },
    { name: 'nvidia.com/gpu', capacity: '4', allocatable: '4', requested: '4', limits: '4', requestedFraction: 1 },
  ],
  accelerator: {
    vendor: 'nvidia',
    family: 'Ada Lovelace',
    product: 'NVIDIA-L40S',
    memoryMiB: 46068,
    mig: false,
    resource: 'nvidia.com/gpu',
    count: 4,
    allocatable: 4,
  },
}

describe('DetailPanel nodes', () => {
  it('a node shows the accelerator icon in the header and the Resources card', async () => {
    const r = await open((t) => objectHandlers(t, { NodeResources: async () => NODE_SUMMARY }))
    act(() => usePanes.getState().update('pane-1', { gvr: NODES, selection: NODE }))
    const card = await screen.findByRole('region', { name: 'Resources' })
    expect(await within(card).findByText('GPU (nvidia.com/gpu)')).toBeInTheDocument()
    expect(screen.getByRole('img', { name: 'L40S (Ada Lovelace) accelerator' })).toBeInTheDocument()
    expect(r.t.calls.filter((c) => c[0] === 'NodeResources')).toEqual([['NodeResources', NODE]])
  })

  it('does not call NodeResources for a cluster that is not usable', async () => {
    const r = await open((t) => objectHandlers(t, { NodeResources: async () => NODE_SUMMARY }))
    act(() => r.clusters.setState({ liveClusters: [] }))
    act(() => usePanes.getState().update('pane-1', { gvr: NODES, selection: NODE }))
    expect(await screen.findByRole('region', { name: 'Resources' })).toHaveTextContent(/Not connected/)
    expect(r.t.calls.some((c) => c[0] === 'NodeResources')).toBe(false)
  })

  it('a Pod shows its total requests and limits from PodResources', async () => {
    const lines = [{ name: 'cpu', capacity: '', allocatable: '', requested: '250m', limits: '', requestedFraction: 0, limitUnbounded: true }]
    const r = await open((t) => objectHandlers(t, { PodResources: async () => ({ lines }) }))
    const card = await screen.findByRole('region', { name: 'Resources' })
    expect(await within(card).findByText('250m')).toBeInTheDocument()
    const calls = r.t.calls.filter((c) => c[0] === 'PodResources')
    expect(calls[0]).toEqual(['PodResources', POD])
  })

  it('stops calling PodResources once the cluster is not usable', async () => {
    const r = await open((t) => objectHandlers(t, { PodResources: async () => ({ lines: [] }) }))
    await screen.findByRole('region', { name: 'Resources' })
    await waitFor(() => expect(r.t.calls.filter((c) => c[0] === 'PodResources')).toHaveLength(1))
    act(() => r.clusters.setState({ liveClusters: [] }))
    // The object subscription is gated too: the pod overview drops back to loading.
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Resources' })).toBeNull())
    act(() => {
      hiddenToggle()
    })
    await act(async () => {})
    expect(r.t.calls.filter((c) => c[0] === 'PodResources')).toHaveLength(1)
  })
})

function secretMap(name: string): Record<string, unknown> {
  return {
    apiVersion: 'v1',
    kind: 'Secret',
    metadata: {
      name,
      namespace: 'default',
      resourceVersion: '3',
      annotations: { 'kubectl.kubernetes.io/last-applied-configuration': '{"data":{"password":"c2VjcmV0"}}' },
    },
    data: { password: 'c2VjcmV0' },
  }
}

describe('DetailPanel secrets', () => {
  const secret = (name: string): ObjectRef => ({ cluster: 'c1', gvr: SECRETS, namespace: 'default', name })
  const secretHandlers = (t: () => MemoryTransport): MemoryHandlers =>
    objectHandlers(t, {
      Get: async (ref: ObjectRef, o: GetOptions) =>
        kobj(ref, `kind: Secret\ndata:\n  password: ${o.revealSecret ? 'c2VjcmV0' : '"***"'}\n`, '3', 'Secret'),
    })

  async function openSecret(name: string, readOnly = false) {
    const r = await open(secretHandlers, { readOnly })
    act(() => usePanes.getState().update('pane-1', { gvr: SECRETS, selection: secret(name) }))
    return r
  }

  it('shows masked values read-only; Reveal needs a confirm click, then allows editing', async () => {
    const { t } = await openSecret('db')
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue('kind: Secret\ndata:\n  password: "***"\n'))
    expect(editor).toHaveAttribute('readonly')
    await userEvent.click(screen.getByRole('button', { name: 'Reveal' }))
    expect(t.calls.filter((c) => c[0] === 'Get' && (c[2] as GetOptions).revealSecret)).toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'Show values' }))
    await waitFor(() => expect(editor).toHaveValue('kind: Secret\ndata:\n  password: c2VjcmV0\n'))
    expect(editor).not.toHaveAttribute('readonly')
  })

  it('re-masks when the selection changes', async () => {
    const { t } = await openSecret('db')
    let editor = await yamlTab()
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('"***"'))
    await userEvent.click(screen.getByRole('button', { name: 'Reveal' }))
    await userEvent.click(screen.getByRole('button', { name: 'Show values' }))
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('c2VjcmV0'))
    act(() => usePanes.getState().update('pane-1', { selection: secret('other') }))
    act(() => usePanes.getState().update('pane-1', { selection: secret('db') }))
    editor = await yamlTab()
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('"***"'))
    expect(editor).toHaveAttribute('readonly')
    const gets = t.calls.filter((c) => c[0] === 'Get').map((c) => [(c[1] as ObjectRef).name, (c[2] as GetOptions).revealSecret])
    expect(gets.at(-1)).toEqual(['db', false])
    expect(JSON.stringify(usePanes.getState())).not.toContain('c2VjcmV0')
  })

  it('hides the last-applied annotation of a Secret in the overview', async () => {
    await openSecret('db')
    await screen.findByText('db', { selector: 'dd' })
    expect(screen.queryByText(/last-applied-configuration/)).toBeNull()
    expect(screen.queryByText(/c2VjcmV0/)).toBeNull()
  })

  it('re-masks a revealed Secret as soon as the cluster turns read-only', async () => {
    const { t } = await openSecret('db')
    const editor = await yamlTab()
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('"***"'))
    await userEvent.click(screen.getByRole('button', { name: 'Reveal' }))
    await userEvent.click(screen.getByRole('button', { name: 'Show values' }))
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('c2VjcmV0'))
    act(() => t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { tags: { production: false, readOnly: true } }) }))
    // Synchronously gone: no revealed value is on screen while the masked copy loads.
    expect(screen.queryByText('Secret values are visible')).toBeNull()
    expect(screen.queryByDisplayValue(/c2VjcmV0/)).toBeNull()
    const masked = await screen.findByRole('textbox', { name: 'YAML editor' })
    await waitFor(() => expect((masked as HTMLTextAreaElement).value).toContain('"***"'))
    expect(masked).toHaveAttribute('readonly')
    const gets = t.calls.filter((c) => c[0] === 'Get').map((c) => (c[2] as GetOptions).revealSecret)
    expect(gets.at(-1)).toBe(false)
  })

  it('read-only disables Reveal', async () => {
    await openSecret('db', true)
    await yamlTab()
    const b = screen.getByRole('button', { name: 'Reveal' })
    expect(b).toBeDisabled()
    expect(b.closest('[title]')).toHaveAttribute('title', READ_ONLY_TOOLTIP)
  })

  it('asks before a tab change discards an edited key', async () => {
    await openSecret('db')
    await userEvent.click(await screen.findByRole('button', { name: 'Show password' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Edit password' }))
    await userEvent.type(screen.getByRole('textbox', { name: 'Value of password' }), '!')
    await userEvent.click(screen.getByRole('tab', { name: 'YAML' }))
    expect(screen.getByRole('alert')).toHaveTextContent('unsaved changes')
    expect(screen.getByRole('tab', { name: 'Overview' })).toHaveAttribute('aria-selected', 'true')
    await userEvent.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(screen.getByRole('tab', { name: 'YAML' })).toHaveAttribute('aria-selected', 'true')
  })

  it('production disables Reveal and re-masks a revealed Secret', async () => {
    const { t } = await openSecret('db')
    const editor = await yamlTab()
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('"***"'))
    await userEvent.click(screen.getByRole('button', { name: 'Reveal' }))
    await userEvent.click(screen.getByRole('button', { name: 'Show values' }))
    await waitFor(() => expect((editor as HTMLTextAreaElement).value).toContain('c2VjcmV0'))
    act(() => t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { tags: { production: true, readOnly: false } }) }))
    expect(screen.queryByDisplayValue(/c2VjcmV0/)).toBeNull()
    const masked = await screen.findByRole('textbox', { name: 'YAML editor' })
    await waitFor(() => expect((masked as HTMLTextAreaElement).value).toContain('"***"'))
    expect(masked).toHaveAttribute('readonly')
    const b = screen.getByRole('button', { name: 'Reveal' })
    expect(b).toBeDisabled()
    expect(b.closest('[title]')).toHaveAttribute('title', PROD_SECRET_TOOLTIP)
  })

  it('keyboard and palette intents honour the read-only guard', async () => {
    const ro = await open((t) => ({ ...objectHandlers(t), OpenExec: async () => 'x1' }), { readOnly: true })
    expect(await screen.findByRole('region', { name: 'Properties' })).toBeInTheDocument()
    act(() => useIntents.getState().send('pane-1', 'delete'))
    act(() => useIntents.getState().send('pane-1', 'shell'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(ro.dock.getState().tabs).toEqual([])
    expect(useIntents.getState().intent).toBeNull()
    ro.unmount()

    await open((t) => objectHandlers(t))
    expect(await screen.findByRole('region', { name: 'Properties' })).toBeInTheDocument()
    act(() => useIntents.getState().send('pane-1', 'delete'))
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
  })
})


describe('DetailPanel Diagnose', () => {
  it('asks the provider only once Diagnose is pressed, by button or palette intent', async () => {
    const over: MemoryHandlers = {
      GetSettings: async () => ({ ai: { providers: [{ name: 'p', kind: 'openaicompat', model: 'm' }], preview: 'never' } }) as never,
      StartAI: async () => 's1',
      CloseSession: async () => {},
    }
    let transport: MemoryTransport
    const { t } = await renderWithSpar(<DetailPanel paneId="pane-1" />, objectHandlers(() => transport, over))
    transport = t
    act(() => usePanes.getState().update('pane-1', { selection: POD }))
    const button = await screen.findByRole('button', { name: 'Diagnose' })
    expect(t.calls.some((c) => c[0] === 'StartAI')).toBe(false)

    await userEvent.click(button)
    await waitFor(() => expect(t.calls).toContainEqual(['StartAI', { feature: 'diagnose', object: POD, provider: 'p' }]))
    expect(screen.getByRole('tab', { name: 'AI' })).toHaveAttribute('aria-selected', 'true')
    await userEvent.click(screen.getByRole('tab', { name: 'Events' }))
    expect(t.calls.some((c) => c[0] === 'CloseSession')).toBe(false)

    act(() => useIntents.getState().send('pane-1', 'diagnose'))
    await waitFor(() => expect(t.calls.filter((c) => c[0] === 'StartAI')).toHaveLength(2))
  })

  it('asks before leaving unsaved edits, and sends nothing on Keep editing', async () => {
    const { t } = await open((t) =>
      objectHandlers(t, {
        GetSettings: async () => ({ ai: { providers: [{ name: 'p', kind: 'openaicompat', model: 'm' }], preview: 'never' } }) as never,
        StartAI: async () => 's1',
        CloseSession: async () => {},
      }),
    )
    const editor = await yamlTab()
    await waitFor(() => expect(editor).toHaveValue(podYaml('5')))
    fireEvent.change(editor, { target: { value: podYaml('5', 'x: 1\n') } })
    const asked = () => t.calls.filter((c) => c[0] === 'GetSettings' || c[0] === 'StartAI').map((c) => c[0])
    const before = asked()

    await userEvent.click(screen.getByRole('button', { name: 'Diagnose' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Keep editing' }))
    expect(asked()).toEqual(before)
    expect(screen.getByRole('tab', { name: 'YAML' })).toHaveAttribute('aria-selected', 'true')

    await userEvent.click(screen.getByRole('button', { name: 'Diagnose' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Discard changes' }))
    await waitFor(() => expect(asked()).toContain('StartAI'))
  })
})

describe('DetailPanel with two panes on one object', () => {
  function Focused() {
    return <DetailPanel paneId={usePanes((s) => s.focused)} />
  }

  async function twoPanes(preview: 'always' | 'never') {
    let transport: MemoryTransport
    let previews = 0
    let sessions = 0
    const r = await renderWithSpar(
      <Focused />,
      objectHandlers(() => transport, {
        GetSettings: async () => ({ ai: { providers: [{ name: 'p', kind: 'openaicompat', model: 'm' }], preview } }) as never,
        PreviewAI: async () => {
          previews++
          return { provider: 'p', local: false, body: `BODY ${previews}`, tokens: 1, previewId: `v${previews}` }
        },
        StartAI: async () => `s${++sessions}`,
        CloseSession: async () => {},
      }),
    )
    transport = r.t
    useAIThreads.setState({ threads: {}, previewed: [] })
    act(() =>
      usePanes.setState({
        panes: ['pane-1', 'pane-2'].map((id) => ({ ...newPane(id), gvr: PODS, selection: POD })),
        focused: 'pane-1',
      }),
    )
    const focus = (id: string) => act(() => usePanes.getState().focus(id))
    const diagnose = async () => userEvent.click(await screen.findByRole('button', { name: 'Diagnose' }))
    return { t: r.t, focus, diagnose }
  }

  it('sends the preview that is on screen after a change of focus', async () => {
    const { t, focus, diagnose } = await twoPanes('always')
    await diagnose()
    await screen.findByRole('dialog')
    focus('pane-2')
    await diagnose()
    await screen.findByRole('dialog')
    focus('pane-1')
    if (!screen.queryByRole('dialog')) await diagnose()
    const shown = (await screen.findByLabelText('Request body')).textContent!.replace('BODY ', '')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    await waitFor(() => expect(t.calls.some((c) => c[0] === 'StartAI')).toBe(true))
    expect(t.calls.find((c) => c[0] === 'StartAI')?.[1]).toMatchObject({ previewId: `v${shown}` })
  })

  it('leaves no run streaming behind a change of focus', async () => {
    const { t, focus, diagnose } = await twoPanes('never')
    await diagnose()
    await screen.findByRole('button', { name: 'Stop' })
    focus('pane-2')
    await diagnose()
    await screen.findByRole('button', { name: 'Stop' })
    focus('pane-1')
    await userEvent.click(await screen.findByRole('tab', { name: 'AI' }))
    expect(screen.getByText('Stopped.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Stop' })).not.toBeInTheDocument()
    await waitFor(() =>
      expect(t.calls.filter((c) => c[0] === 'CloseSession')).toEqual([
        ['CloseSession', 's1'],
        ['CloseSession', 's2'],
      ]),
    )
  })
})
