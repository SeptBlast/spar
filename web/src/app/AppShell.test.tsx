import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { isMac } from '@/features/catalog/keyboard'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore, DEFAULT_DOCK_HEIGHT } from '@/features/dock/dockStore'
import { DETAIL_MAX_WIDTH, DETAIL_MIN_WIDTH, initialPanesState, usePanes } from '@/state/panes'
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
    Debug: async () => ({ version: '0.1.0', activeInformers: 3, subscriptions: 2, sessions: 0 }),
    DisconnectCluster: async () => {},
    Subscribe: async (q) => {
      const id = `sub-${q.gvr.resource}`
      setTimeout(() =>
        t.emit({ type: 'snapshot', subId: id, rows: q.gvr.resource === 'nodes' ? [node('n1'), node('n2')] : [] }),
      )
      return id
    },
  })
  const clusters = createClusterStore(t)
  const dock = createDockStore(t, clusters)
  await act(async () => {
    await clusters.getState().start()
    clusters.getState().focus('c1')
  })
  render(
    <SparProvider transport={t} clusters={clusters} dock={dock}>
      <AppShell clusters={clusters} desktop />
    </SparProvider>,
  )
  return { root: screen.getByTestId('app-shell'), clusters, t, dock }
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

  it('disconnecting the last cluster returns the pane to the cluster picker and drops the production border', async () => {
    const { root, clusters } = await shell(true)
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODE_TYPE.gvr }))
    expect(root).toHaveAttribute('data-production', 'true')
    await act(async () => {
      await clusters.getState().disconnect('c1')
    })
    expect(usePanes.getState().panes[0].cluster).toBe('')
    expect(clusters.getState().focusedCluster).toBeNull()
    expect(root).not.toHaveAttribute('data-production')
    // The workspace lists clusters to pick from, not an empty Connect pane.
    expect(await screen.findByRole('list', { name: 'Clusters' })).toBeInTheDocument()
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

  it('detail splitter clamps to min/max and collapses', async () => {
    await shell(false)
    // No selection: no detail panel, and its toggle is disabled.
    expect(screen.queryByRole('complementary', { name: 'Details' })).toBeNull()
    expect(screen.queryByRole('separator', { name: 'Resize details' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Toggle detail panel' })).toBeDisabled()
    act(() =>
      usePanes.getState().update('pane-1', {
        selection: { cluster: 'c1', gvr: NODE_TYPE.gvr, namespace: '', name: 'n1' },
      }),
    )
    const sep = screen.getByRole('separator', { name: 'Resize details' })
    expect(screen.getByRole('complementary', { name: 'Details' }).style.width).toBe('360px')
    sep.focus()
    await userEvent.keyboard('{ArrowLeft}')
    expect(usePanes.getState().detailWidth).toBe(376)
    await userEvent.keyboard('{Home}')
    expect(usePanes.getState().detailWidth).toBe(DETAIL_MAX_WIDTH)
    await userEvent.keyboard('{End}')
    expect(usePanes.getState().detailWidth).toBe(DETAIL_MIN_WIDTH)
    // Enter collapses; the splitter stays so Enter can bring the panel back.
    await userEvent.keyboard('{Enter}')
    expect(screen.queryByRole('complementary', { name: 'Details' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Toggle detail panel' })).toHaveAttribute('aria-pressed', 'false')
    screen.getByRole('separator', { name: 'Resize details' }).focus()
    await userEvent.keyboard('{Enter}')
    expect(screen.getByRole('complementary', { name: 'Details' }).style.width).toBe(`${DETAIL_MIN_WIDTH}px`)
  })

  it('dock height persists', async () => {
    const { dock } = await shell(false)
    act(() => dock.getState().setOpen(true))
    const sep = screen.getByRole('separator', { name: 'Resize dock' })
    sep.focus()
    await userEvent.keyboard('{ArrowUp}')
    expect(dock.getState().serialize().height).toBe(DEFAULT_DOCK_HEIGHT + 16)
    expect(screen.getByRole('region', { name: 'Dock' }).style.height).toBe(`${DEFAULT_DOCK_HEIGHT + 16}px`)
    // Hiding and showing the dock keeps its height.
    act(() => dock.getState().toggle())
    act(() => dock.getState().toggle())
    expect(screen.getByRole('region', { name: 'Dock' }).style.height).toBe(`${DEFAULT_DOCK_HEIGHT + 16}px`)
  })

  it('⌘K opens the palette; a command runs and closes it', async () => {
    // cmdk scrolls the active item into view; jsdom has no layout.
    Element.prototype.scrollIntoView ??= () => {}
    await shell(false)
    fireEvent.keyDown(document.body, { key: 'k', code: 'KeyK', ctrlKey: !isMac, metaKey: isMac })
    const dialog = await screen.findByRole('dialog', { name: 'Command palette' })
    await userEvent.type(within(dialog).getByRole('combobox'), 'debug panel')
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const debug = await screen.findByRole('complementary', { name: 'Debug' })
    expect(await within(debug).findByText('3')).toBeInTheDocument()
    expect(within(debug).getByText('0.1.0')).toBeInTheDocument()
  })
})

