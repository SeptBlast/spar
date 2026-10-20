import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { initialPanesState, usePanes } from '@/state/panes'
import { clusterInfo } from '@/test/spar'
import { createMemoryTransport } from '@/transport/memory'
import type { ClusterInfo, ResourceType, Row } from '@/transport/types'
import { AppShell } from './AppShell'
import { SparProvider } from './SparContext'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const NODE_TYPE: ResourceType = {
  gvr: { group: '', version: 'v1', resource: 'nodes' },
  kind: 'Node',
  namespaced: false,
  verbs: ['list', 'watch'],
  category: 'Cluster',
  columns: [],
}

async function shell(production: boolean, more: ClusterInfo[] = []) {
  usePanes.setState(initialPanesState())
  const t = createMemoryTransport({
    ListClusters: async () => [clusterInfo('c1', { tags: { production, readOnly: false } }), ...more],
    ConnectCluster: async () => {},
    GetHotbar: async () => [],
    ListResourceTypes: async () => [NODE_TYPE],
    Unsubscribe: async () => {},
    Subscribe: async (q) => {
      const id = `sub-${q.gvr.resource}`
      setTimeout(() => t.emit({ type: 'snapshot', subId: id, rows: q.gvr.resource === 'nodes' ? [node('n1'), node('n2')] : [] }))
      return id
    },
  })
  const clusters = createClusterStore(t)
  await act(async () => {
    await clusters.getState().start()
    clusters.getState().focus('c1')
  })
  render(
    <SparProvider transport={t} clusters={clusters}>
      <AppShell clusters={clusters} desktop />
    </SparProvider>,
  )
  return screen.getByTestId('app-shell')
}

function node(name: string): Row {
  return {
    key: `c1//${name}`,
    uid: name,
    cluster: 'c1',
    namespace: '',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

describe('AppShell', () => {
  it('puts a red accent border on the shell for a production cluster', async () => {
    const root = await shell(true)
    expect(root).toHaveAttribute('data-production', 'true')
    expect(root.className).toContain('border-production')
  })

  it('shows the navigation tree under an expanded cluster instead of a resource sidebar', async () => {
    await shell(false)
    expect(screen.queryByRole('complementary', { name: 'Resources' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Expand c1' }))
    expect(await screen.findByRole('treeitem', { name: 'Overview' })).toBeInTheDocument()
    await userEvent.click(within(screen.getByRole('treeitem', { name: 'Overview' })).getByText('Overview'))
    expect(await screen.findByRole('heading', { name: 'Overview' })).toBeInTheDocument()
    expect(screen.getByText('GPU inventory arrives with Task 25.')).toBeInTheDocument()
    await waitFor(() => expect(screen.getByTestId('overview-node-count')).toHaveTextContent('2'))
  })

  it('a pane pinned by the navigation tree follows a later catalog click to another cluster', async () => {
    await shell(false, [clusterInfo('c2')])
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1' }))
    await userEvent.click(screen.getByTestId('cluster-c2'))
    expect(usePanes.getState().panes[0].cluster).toBe('c2')
  })

  it('has no production accent otherwise', async () => {
    const root = await shell(false)
    expect(root).not.toHaveAttribute('data-production')
    expect(root.className).not.toContain('border-production')
  })
})
