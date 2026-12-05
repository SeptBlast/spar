import { act, fireEvent, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { initialPanesState, usePanes } from '@/state/panes'
import type { Query, ResourceType, Row } from '@/transport/types'
import { Workspace as SplitWorkspace } from './Workspace'

const NODES = { group: '', version: 'v1', resource: 'nodes' }
const NODE_TYPE: ResourceType = { gvr: NODES, kind: 'Node', namespaced: false, verbs: ['list'], category: 'Cluster', columns: [] }

function node(cluster: string, name: string): Row {
  return {
    key: `${cluster}//${name}`,
    uid: `${cluster}-${name}`,
    cluster,
    namespace: '',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

fakeLayout()

beforeEach(() => usePanes.setState(initialPanesState()))

async function render() {
  const subs: Query[] = []
  const r = await renderWithSpar(<SplitWorkspace />, {
    ListClusters: async () => [
      clusterInfo('c1', { name: 'dev' }),
      clusterInfo('c2', { name: 'prod', tags: { production: true, readOnly: true } }),
    ],
    ListResourceTypes: async () => [NODE_TYPE],
    Subscribe: async (q) => {
      subs.push(q)
      const id = `sub-${subs.length}`
      const rows = q.clusters.flatMap((c) => [node(c, `${c}-n1`)])
      setTimeout(() => r.t.emit({ type: 'snapshot', subId: id, columns: [{ name: 'Name', type: 'string' }], rows }))
      return id
    },
    Unsubscribe: async () => {},
  })
  await act(async () => {
    await r.clusters.getState().connect('c2', { focus: false })
  })
  return { ...r, subs }
}

describe('SplitWorkspace', () => {
  it('SplitWorkspace renders independent clusters per pane with production accent', async () => {
    const { subs } = await render()
    act(() => {
      usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODES })
      usePanes.getState().split('pane-1', 'h')
      usePanes.getState().update(usePanes.getState().panes[1].id, { cluster: 'c2' })
    })
    const panes = await screen.findAllByRole('region', { name: /^Pane / })
    expect(panes).toHaveLength(2)
    const [a, b] = panes
    expect(await within(a).findByText('c1-n1')).toBeInTheDocument()
    expect(await within(b).findByText('c2-n1')).toBeInTheDocument()
    expect(within(a).queryByText('production')).toBeNull()
    expect(within(b).getByText('production')).toBeInTheDocument()
    expect(b).toHaveAttribute('data-production', 'true')
    expect(within(b).getByText('read-only')).toBeInTheDocument()
    expect(subs.map((q) => q.clusters)).toEqual(expect.arrayContaining([['c1'], ['c2']]))

    // Clicking a pane focuses it; the close button removes it.
    fireEvent.pointerDown(a)
    expect(usePanes.getState().focused).toBe('pane-1')
    expect(a).toHaveAttribute('data-focused', 'true')
    await userEvent.click(within(b).getByRole('button', { name: 'Close pane' }))
    expect(screen.getAllByRole('region', { name: /^Pane / })).toHaveLength(1)
    // The last pane has no close button.
    expect(screen.queryByRole('button', { name: 'Close pane' })).toBeNull()
  })

  it('a merged compare pane lists every cluster with a Cluster column', async () => {
    const { subs } = await render()
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODES, compareClusters: ['c1', 'c2'] }))
    const pane = (await screen.findAllByRole('region', { name: /^Pane / }))[0]
    expect(await within(pane).findByText('c2-n1')).toBeInTheDocument()
    expect(within(pane).getByText('c1-n1')).toBeInTheDocument()
    expect(within(pane).getByRole('columnheader', { name: /Cluster/ })).toBeInTheDocument()
    expect(within(pane).getByText(/Comparing 2 clusters/)).toBeInTheDocument()
    expect(subs.at(-1)?.clusters).toEqual(['c1', 'c2'])
    await userEvent.click(within(pane).getByRole('button', { name: 'Stop comparing' }))
    expect(usePanes.getState().panes[0].compareClusters).toBeUndefined()
  })
})
