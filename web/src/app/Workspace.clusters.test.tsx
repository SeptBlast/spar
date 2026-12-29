import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { usePanes } from '@/state/panes'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import type { MemoryTransport } from '@/transport/memory'
import type { ClusterInfo, ClusterState, Query, Row } from '@/transport/types'
import { Workspace } from './Workspace'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const cols = [
  { name: 'Name', type: 'string' },
  { name: 'Namespace', type: 'string' },
]

// The same pod name in both clusters.
const row = (cluster: string): Row => ({
  key: `${cluster}/shop/web`,
  uid: cluster,
  cluster,
  namespace: 'shop',
  name: 'web',
  resourceVersion: '1',
  cells: ['shop'],
  status: 'ok',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
})

const infos = (): ClusterInfo[] => [
  clusterInfo('c1', { name: 'dev' }),
  clusterInfo('c2', { name: 'prod', tags: { production: true, readOnly: false } }),
]

async function render(connected: string[]) {
  let t!: MemoryTransport
  let seq = 0
  const queries: Query[] = []
  const r = await renderWithSpar(<Workspace />, {
    ListClusters: async () => infos().map((c) => ({ ...c, state: connected.includes(c.id) ? 'ready' : 'disconnected' })),
    Subscribe: async (q) => {
      const id = `sub-${++seq}`
      if (q.gvr.resource !== 'pods') return id
      queries.push(q)
      t.emit({ type: 'snapshot', subId: id, columns: cols, rows: q.clusters.map(row) })
      return id
    },
    PodMetrics: async (cluster) => ({ 'shop/web': { cpu: cluster === 'c1' ? '11m' : '22m', memory: '1Mi' } }),
    ListResourceTypes: async () => [{ gvr: PODS, kind: 'Pod', namespaced: true, verbs: [], category: 'Workloads', columns: [] }],
    DeleteMany: async (refs) => refs.map((ref) => ({ ref })),
  })
  t = r.t
  const compare = () =>
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, compareClusters: ['c1', 'c2'] }))
  const state = (id: string, s: ClusterState, over: Partial<ClusterInfo> = {}) =>
    act(() => t.emit({ type: 'cluster-state', cluster: { ...infos().find((c) => c.id === id)!, state: s, ...over } }))
  return { ...r, queries, compare, state }
}

const rows = () => screen.queryAllByTestId('resource-row')

fakeLayout()

describe('merged compare', () => {
  it('selects a row of any compared cluster and shows each cluster its own metrics', async () => {
    const { compare } = await render(['c1', 'c2'])
    compare()
    await waitFor(() => expect(rows()).toHaveLength(2))
    await waitFor(() => expect(rows()[1]).toHaveTextContent('22m'))
    expect(rows()[0]).toHaveTextContent('11m')
    await userEvent.click(within(rows()[1]).getByText('web'))
    expect(usePanes.getState().panes[0].selection).toMatchObject({ cluster: 'c2', name: 'web' })
  })

  it('offers a Connect per unavailable cluster and lists the others', async () => {
    const { compare, t, queries } = await render(['c1'])
    compare()
    await waitFor(() => expect(rows()).toHaveLength(1))
    expect(queries.at(-1)?.clusters).toEqual(['c1'])
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster')).toEqual([])
    await userEvent.click(screen.getByRole('button', { name: 'Connect prod' }))
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster')).toEqual([['ConnectCluster', 'c2']])
  })

  it('bulk delete confirms the production cluster of the targets', async () => {
    const { compare, t } = await render(['c1', 'c2'])
    compare()
    await waitFor(() => expect(rows()).toHaveLength(2))
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    await userEvent.click(screen.getByRole('button', { name: /Delete selected/ }))
    const del = screen.getByRole('button', { name: 'Delete 2 objects' })
    expect(del).toBeDisabled()
    await userEvent.type(screen.getByRole('textbox', { name: 'Type delete 1 to confirm on prod' }), 'delete 1')
    await userEvent.click(del)
    await waitFor(() => expect(t.calls.filter((c) => c[0] === 'DeleteMany')).toHaveLength(2))
    expect(t.calls.filter((c) => c[0] === 'DeleteMany').map((c) => c[2])).toEqual([{ confirm: '' }, { confirm: 'delete 1' }])
  })
})

describe('unreachable cluster', () => {
  it('keeps the cached rows under a banner and subscribes again on recovery', async () => {
    const { state, queries } = await render(['c1'])
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS }))
    await waitFor(() => expect(rows()).toHaveLength(1))
    const before = queries.length
    state('c1', 'unreachable', { lastReadyAt: '2026-10-20T10:00:00Z' })
    expect(screen.getByRole('status')).toHaveTextContent(/Unreachable since .*2026.* - showing cached data/)
    expect(rows()).toHaveLength(1)
    // A retry in progress keeps them too.
    state('c1', 'connecting')
    expect(rows()).toHaveLength(1)
    expect(queries).toHaveLength(before)
    state('c1', 'ready')
    await waitFor(() => expect(queries).toHaveLength(before + 1))
    expect(screen.queryByText(/showing cached data/)).toBeNull()
    expect(rows()).toHaveLength(1)
  })
})

describe('resource type guard', () => {
  it('clears an unserved type in a pane that is not focused', async () => {
    await render(['c1'])
    act(() => {
      const panes = usePanes.getState()
      panes.update('pane-1', { cluster: 'c1', gvr: { group: 'x.io', version: 'v1', resource: 'widgets' } })
      panes.split('pane-1', 'h')
      panes.update(usePanes.getState().focused, { gvr: PODS })
    })
    await waitFor(() => expect(usePanes.getState().panes[0].gvr).toBeNull())
    expect(usePanes.getState().panes[1].gvr).toEqual(PODS)
  })
})
