import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { initialPanesState, usePanes } from '@/state/panes'
import { fakeLayout } from '@/test/spar'
import type { ColumnHeader, ResourceType, Row } from '@/transport/types'
import { ResourceTable } from '../ResourceTable'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const cols: ColumnHeader[] = [
  { name: 'Name', type: 'string' },
  { name: 'Namespace', type: 'string' },
  { name: 'Ready', type: 'string' },
  { name: 'Status', type: 'string' },
  { name: 'Restarts', type: 'integer' },
  { name: 'GPUs', type: 'string' },
  { name: 'Node', type: 'string' },
  { name: 'QoS', type: 'string' },
  { name: 'Controlled By', type: 'string' },
]
const types: ResourceType[] = [
  { gvr: { group: 'apps', version: 'v1', resource: 'replicasets' }, kind: 'ReplicaSet', namespaced: true, verbs: [], category: 'Workloads', columns: [] },
  { gvr: { group: '', version: 'v1', resource: 'nodes' }, kind: 'Node', namespaced: false, verbs: [], category: 'Cluster', columns: [] },
]
const pod: Row = {
  key: 'c1/u1',
  uid: 'u1',
  cluster: 'c1',
  namespace: 'shop',
  name: 'web-1',
  resourceVersion: '1',
  cells: ['1/1', 'Running', '0', '', 'gpu-node-7', 'Burstable', 'ReplicaSet/web-5d8f'],
  status: 'ok',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
  owner: { apiVersion: 'apps/v1', kind: 'ReplicaSet', name: 'web-5d8f' },
}
const state = applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 's', columns: cols, rows: [pod] })
const pane = () => usePanes.getState().panes[0]

fakeLayout()

beforeEach(() => {
  usePanes.setState(initialPanesState())
  usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, search: 'web' })
})

describe('LinkCell', () => {
  it('LinkCell navigates', async () => {
    const onSelect = vi.fn()
    const { unmount } = render(<ResourceTable paneId="pane-1" state={state} onSelect={onSelect} types={types} />)

    // Node: opens Nodes and selects the node, without selecting the pod row.
    await userEvent.click(screen.getByRole('link', { name: 'gpu-node-7' }))
    expect(onSelect).not.toHaveBeenCalled()
    expect(pane().gvr).toEqual({ group: '', version: 'v1', resource: 'nodes' })
    expect(pane().selection).toEqual({ cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' }, namespace: '', name: 'gpu-node-7' })

    // Back restores the Pods view.
    act(() => usePanes.getState().back('pane-1'))
    expect(pane().gvr).toEqual(PODS)
    expect(pane().search).toBe('web')
    expect(pane().selection).toBeNull()

    // Controlled By: the owner kind in the same cluster, selected.
    await userEvent.click(screen.getByRole('link', { name: 'ReplicaSet/web-5d8f' }))
    expect(pane().gvr).toEqual({ group: 'apps', version: 'v1', resource: 'replicasets' })
    expect(pane().selection).toEqual({
      cluster: 'c1',
      gvr: { group: 'apps', version: 'v1', resource: 'replicasets' },
      namespace: 'shop',
      name: 'web-5d8f',
    })
    act(() => usePanes.getState().back('pane-1'))

    // Namespace: the Pods view filtered to that namespace.
    await userEvent.click(screen.getByRole('link', { name: 'shop' }))
    expect(pane().gvr).toEqual(PODS)
    expect(pane().namespaces).toEqual(['shop'])
    expect(pane().selection).toBeNull()

    act(() => usePanes.getState().back('pane-1'))
    expect(pane().namespaces).toEqual([])
    act(() => usePanes.getState().forward('pane-1'))
    expect(pane().namespaces).toEqual(['shop'])
    unmount()
  })

  it('an owner kind the cluster does not serve is plain text', () => {
    render(<ResourceTable paneId="pane-1" state={state} onSelect={() => {}} types={[]} />)
    expect(screen.queryByRole('link', { name: 'ReplicaSet/web-5d8f' })).toBeNull()
    expect(screen.getByText('ReplicaSet/web-5d8f')).toBeInTheDocument()
  })
})
