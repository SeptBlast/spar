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

function rtOf(gvr: ResourceType['gvr'], kind: string): ResourceType {
  return { ...NODE_TYPE, gvr, kind, namespaced: true, category: 'Custom Resources' }
}

interface ShellOpts {
  more?: ClusterInfo[]
  hotbar?: string[]
  types?: Record<string, ResourceType[]>
}

async function shell(production: boolean, opts: ShellOpts = {}) {
  usePanes.setState(initialPanesState())
  const t = createMemoryTransport({
    ListClusters: async () => [clusterInfo('c1', { tags: { production, readOnly: false } }), ...(opts.more ?? [])],
    ConnectCluster: async () => {},
    GetHotbar: async () => opts.hotbar ?? [],
    ListResourceTypes: async (id) => opts.types?.[id] ?? [NODE_TYPE],
    Unsubscribe: async () => {},
    Subscribe: async (q) => {
      const id = `sub-${q.gvr.resource}`
      setTimeout(() =>
        t.emit({ type: 'snapshot', subId: id, rows: q.gvr.resource === 'nodes' ? [node('n1'), node('n2')] : [] }),
      )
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
  return { root: screen.getByTestId('app-shell'), clusters, t }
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
    const { root } = await shell(true)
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
    // No ClusterSummary handler here: the Overview reports the failure and keeps the node count.
    expect(await screen.findByRole('alert')).toHaveTextContent(/cluster summary/)
    await waitFor(() => expect(screen.getByTestId('overview-node-count')).toHaveTextContent('2'))
  })

  describe('panes follow explicit activations only', () => {
    const CRD = { group: 'example.com', version: 'v1', resource: 'widgets' }
    const pane = () => usePanes.getState().panes[0]

    it('a catalog click moves the focused pane; a background connect does not', async () => {
      const { clusters } = await shell(false, { more: [clusterInfo('c2'), clusterInfo('c3')] })
      act(() => usePanes.getState().update('pane-1', { cluster: 'c1' }))
      await act(async () => {
        await clusters.getState().connect('c3')
      })
      expect(clusters.getState().focusedCluster).toBe('c3')
      expect(pane().cluster).toBe('c1')
      await userEvent.click(screen.getByTestId('cluster-c2'))
      expect(pane().cluster).toBe('c2')
    })

    it('a hotbar click moves the focused pane', async () => {
      await shell(false, { more: [clusterInfo('c2')], hotbar: ['c2'] })
      act(() => usePanes.getState().update('pane-1', { cluster: 'c1' }))
      await userEvent.click(await screen.findByTestId('hotbar-c2'))
      expect(pane().cluster).toBe('c2')
    })

    it('a locked pane does not follow', async () => {
      await shell(false, { more: [clusterInfo('c2')] })
      act(() => usePanes.getState().update('pane-1', { cluster: 'c1', locked: true }))
      await userEvent.click(screen.getByTestId('cluster-c2'))
      expect(pane().cluster).toBe('c1')
    })

    it('resets the resource type when the target cluster does not serve it, and keeps one it does', async () => {
      await shell(false, {
        more: [clusterInfo('c2'), clusterInfo('c3')],
        types: {
          c1: [NODE_TYPE, rtOf(CRD, 'Widget')],
          c2: [NODE_TYPE],
          c3: [NODE_TYPE, rtOf({ ...CRD, version: 'v2' }, 'Widget')],
        },
      })
      act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: CRD }))
      await userEvent.click(screen.getByTestId('cluster-c3'))
      // Served at another version: the pane switches to the served one.
      await waitFor(() => expect(pane().gvr).toEqual({ ...CRD, version: 'v2' }))
      expect(pane().cluster).toBe('c3')
      await userEvent.click(screen.getByTestId('cluster-c2'))
      await waitFor(() => expect(pane().gvr).toBeNull())
      expect(pane().cluster).toBe('c2')
    })
  })

  it('has no production accent otherwise', async () => {
    const { root } = await shell(false)
    expect(root).not.toHaveAttribute('data-production')
    expect(root.className).not.toContain('border-production')
  })
})
