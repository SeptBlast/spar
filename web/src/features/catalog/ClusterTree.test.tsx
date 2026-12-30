import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useCloudDialog } from '@/features/cloud/cloudStore'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createMemoryTransport, type MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'
import { useSummaryCache } from '@/features/overview/summaryCache'
import { ClusterTree } from './ClusterTree'
import { useClusterListPrefs } from './listPrefs'

const KUBE = '/home/u/.kube/config'
const FOLDER = '/home/u/.kube/clusters.d'

function info(
  id: string,
  state: ClusterInfo['state'],
  tags: Partial<ClusterInfo['tags']> = {},
  over: Partial<ClusterInfo> = {},
): ClusterInfo {
  return {
    id,
    name: id,
    server: `https://${id}.example:6443`,
    defaultNamespace: 'default',
    file: KUBE,
    source: KUBE,
    provider: 'generic',
    state,
    tags: { production: false, readOnly: false, ...tags },
    ...over,
  }
}

async function setup(clusters: ClusterInfo[], handlers: MemoryHandlers = {}) {
  const t = createMemoryTransport({
    ListClusters: async () => clusters,
    ConnectCluster: async () => {},
    GetHotbar: async () => [],
    SetHotbar: async () => {},
    ...handlers,
  })
  const store = createClusterStore(t)
  let stop: () => void = () => {}
  await act(async () => {
    stop = await store.getState().start()
  })
  render(<ClusterTree store={store} renderNav={(id) => <li role="presentation">nav for {id}</li>} />)
  return { t, store, stop }
}

describe('ClusterTree', () => {
  it('renders a health dot per cluster state', async () => {
    await setup([info('alpha', 'ready'), info('beta', 'connecting'), info('gamma', 'auth_expired')])
    expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-ok')
    expect(screen.getByTestId('health-dot-beta')).toHaveClass('bg-status-pending', 'animate-pulse')
    expect(screen.getByTestId('health-dot-gamma')).toHaveClass('bg-status-error')
  })

  it('maps every state to its dot colour', async () => {
    await setup([info('d', 'degraded'), info('u', 'unreachable'), info('x', 'disconnected')])
    expect(screen.getByTestId('health-dot-d')).toHaveClass('bg-status-warn')
    expect(screen.getByTestId('health-dot-u')).toHaveClass('bg-status-error')
    expect(screen.getByTestId('health-dot-x')).toHaveClass('bg-status-idle')
  })

  it('updates a dot from a cluster-state event', async () => {
    const { t } = await setup([info('alpha', 'connecting'), info('beta', 'ready')])
    act(() => t.emit({ type: 'cluster-state', cluster: info('alpha', 'unreachable') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-error'))
    expect(screen.getByTestId('health-dot-beta')).toHaveClass('bg-status-ok')
  })

  it('adds a cluster that first appears in a cluster-state event', async () => {
    const { t } = await setup([info('alpha', 'ready')])
    act(() => t.emit({ type: 'cluster-state', cluster: info('new-ctx', 'disconnected') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-new-ctx')).toHaveClass('bg-status-idle'))
  })

  it('marks production with a red ring and read-only with a lock', async () => {
    await setup([
      info('prod', 'ready', { production: true }),
      info('ro', 'ready', { readOnly: true }),
      info('plain', 'ready'),
    ])
    expect(screen.getByTestId('avatar-prod')).toHaveClass('ring-production')
    expect(screen.getByTestId('avatar-plain')).not.toHaveClass('ring-production')
    expect(screen.getByTestId('readonly-ro')).toBeInTheDocument()
    expect(screen.queryByTestId('readonly-plain')).toBeNull()
  })

  it('click connects, adds to the live set and focuses; dot changes only from events', async () => {
    const { t, store } = await setup([info('alpha', 'disconnected'), info('beta', 'ready')])
    await userEvent.click(screen.getByTestId('cluster-alpha'))
    expect(t.calls).toContainEqual(['ConnectCluster', 'alpha'])
    const s = store.getState()
    expect(s.focusedCluster).toBe('alpha')
    expect(s.liveClusters).toEqual(expect.arrayContaining(['alpha', 'beta']))
    // No optimistic UI: still grey until the backend reports a state.
    expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-idle')
    act(() => t.emit({ type: 'cluster-state', cluster: info('alpha', 'ready') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-ok'))
    expect(screen.getByTestId('cluster-alpha')).toHaveAttribute('aria-current', 'true')
  })

  it('disconnects a live cluster from its row button or the D key, without reconnecting', async () => {
    const { t, store } = await setup([info('alpha', 'disconnected'), info('beta', 'disconnected')], {
      DisconnectCluster: async () => {},
    })
    await userEvent.click(screen.getByTestId('cluster-alpha'))
    act(() => store.getState().setExpanded('alpha', true))
    // Only live clusters offer Disconnect.
    expect(screen.queryByRole('button', { name: 'Disconnect beta' })).toBeNull()

    await userEvent.click(screen.getByRole('button', { name: 'Disconnect alpha' }))
    expect(t.calls).toContainEqual(['DisconnectCluster', 'alpha'])
    const s = store.getState()
    expect(s.liveClusters).not.toContain('alpha')
    expect(s.expanded).not.toContain('alpha')
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster')).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'Disconnect alpha' })).toBeNull()

    // The D key on a focused live row.
    await userEvent.click(screen.getByTestId('cluster-beta'))
    screen.getByTestId('cluster-beta').focus()
    await userEvent.keyboard('d')
    expect(t.calls).toContainEqual(['DisconnectCluster', 'beta'])
  })

  it('records a connect error on the cluster', async () => {
    const { SparError } = await import('@/transport/transport')
    const { store } = await setup([info('alpha', 'disconnected')], {
      ConnectCluster: async () => {
        throw new SparError('forbidden', 'nope')
      },
    })
    await act(async () => {
      await store.getState().activate('alpha')
    })
    expect(store.getState().connectErrors.alpha?.code).toBe('forbidden')
  })

  it('keeps several clusters live (multi-live store shape)', async () => {
    const { store } = await setup([info('a', 'disconnected'), info('b', 'disconnected')])
    await act(async () => {
      await store.getState().activate('a')
      await store.getState().connect('b', { focus: false })
    })
    expect(store.getState().liveClusters).toEqual(['a', 'b'])
    expect(store.getState().focusedCluster).toBe('a')
  })

  it('ClusterTree groups by source and filters', async () => {
    const user = userEvent.setup()
    await setup([
      info('arn:aws:eks:ap-south-1:1:cluster/uat', 'disconnected', {}, { provider: 'eks' }),
      info('gke_p_z_main', 'disconnected', {}, { provider: 'gke' }),
      info('rke2', 'disconnected', {}, { source: FOLDER, file: `${FOLDER}/rke2.yaml` }),
      info('aks-1', 'disconnected', {}, { source: FOLDER, file: `${FOLDER}/aks.yaml`, provider: 'aks' }),
    ])
    const local = screen.getByRole('tree', { name: 'Local kubeconfigs' })
    const kubeItem = within(local).getByRole('treeitem', { name: 'config' })
    const folderItem = within(local).getByRole('treeitem', { name: 'clusters.d' })
    expect(within(kubeItem).getByText('config')).toHaveAttribute('title', KUBE)
    expect(within(folderItem).getByText('clusters.d')).toHaveAttribute('title', FOLDER)
    const kube = within(kubeItem).getByRole('group', { name: 'config' })
    const folder = within(folderItem).getByRole('group', { name: 'clusters.d' })
    expect(within(kube).getByTestId('cluster-gke_p_z_main')).toBeInTheDocument()
    expect(within(folder).getByTestId('cluster-rke2')).toBeInTheDocument()
    // Each cluster appears once in the tree.
    expect(screen.getAllByTestId('cluster-rke2')).toHaveLength(1)
    // Provider glyphs.
    expect(screen.getByTestId('provider-arn:aws:eks:ap-south-1:1:cluster/uat')).toHaveAttribute('aria-label', 'EKS')
    expect(screen.getByTestId('provider-gke_p_z_main')).toHaveAttribute('aria-label', 'GKE')
    expect(screen.getByTestId('provider-aks-1')).toHaveAttribute('aria-label', 'AKS')
    // Generic clusters get the small generic glyph too.
    expect(screen.getByTestId('provider-rke2')).toHaveAttribute('aria-label', 'Kubernetes')

    // Filter by provider.
    await user.type(screen.getByRole('searchbox', { name: 'Filter clusters' }), 'aks')
    expect(screen.getByTestId('cluster-aks-1')).toBeInTheDocument()
    expect(screen.queryByTestId('cluster-rke2')).toBeNull()
    expect(screen.queryByRole('treeitem', { name: 'config' })).toBeNull()

    // Filter by name.
    await user.clear(screen.getByRole('searchbox', { name: 'Filter clusters' }))
    await user.type(screen.getByRole('searchbox', { name: 'Filter clusters' }), 'UAT')
    expect(screen.getByTestId('cluster-arn:aws:eks:ap-south-1:1:cluster/uat')).toBeInTheDocument()
    expect(screen.queryByTestId('cluster-gke_p_z_main')).toBeNull()
  })

  it('opens cloud discovery from the Cloud accounts group, calling nothing', async () => {
    const user = userEvent.setup()
    const { t } = await setup([info('a', 'ready')])
    const before = t.calls.length
    const cloud = screen.getByRole('group', { name: /Cloud accounts/ })
    await user.click(within(cloud).getByRole('button', { name: /Connect cloud account/ }))
    expect(useCloudDialog.getState().open).toBe(true)
    expect(t.calls).toHaveLength(before)
    useCloudDialog.getState().setOpen(false)
  })

  it('an EKS ARN shows as its cluster name with region and account, full name on hover', async () => {
    const arn = 'arn:aws:eks:ap-south-1:123456789012:cluster/prod-uat'
    await setup([info(arn, 'disconnected', {}, { provider: 'eks' })])
    const label = screen.getByText('prod-uat')
    expect(label).toHaveAttribute('title', arn)
    expect(screen.getByText('ap-south-1 · 123456789012')).toBeInTheDocument()
    expect(screen.queryByText(arn)).toBeNull()
  })

  it('live clusters move to a Connected group; failures say why on the row', async () => {
    const { t, store } = await setup([info('alpha', 'disconnected'), info('beta', 'disconnected'), info('gamma', 'disconnected')])
    expect(screen.queryByRole('treeitem', { name: /^Connected/ })).toBeNull()
    await userEvent.click(screen.getByTestId('cluster-beta'))
    const connected = screen.getByRole('treeitem', { name: /^Connected/ })
    expect(within(connected).getByTestId('cluster-beta')).toBeInTheDocument()
    // Each cluster appears once: no longer under its source.
    expect(screen.getAllByTestId('cluster-beta')).toHaveLength(1)
    act(() => t.emit({ type: 'cluster-state', cluster: info('beta', 'auth_expired', {}, { message: 'token expired' }) }))
    expect(await within(connected).findByText('Auth expired')).toHaveAttribute('title', 'token expired')
    // A failed cluster offers Reconnect on its row.
    await userEvent.click(within(connected).getByRole('button', { name: 'Reconnect beta' }))
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster' && c[1] === 'beta')).toHaveLength(2)
    expect(store.getState().liveClusters).toContain('beta')
  })

  it('follows the list preferences (sort, hide unreachable) from Settings; the search box is icon-only', async () => {
    useClusterListPrefs.setState({ sort: 'source', hideUnreachable: false })
    await setup([info('zeta', 'disconnected'), info('alpha', 'unreachable'), info('mid', 'disconnected')])
    const order = () => screen.getAllByRole('treeitem', { name: /^(zeta|alpha|mid) / }).map((el) => el.dataset.testid)
    expect(order()).toEqual(['cluster-zeta', 'cluster-alpha', 'cluster-mid'])
    // The controls live in Settings, not the sidebar.
    expect(screen.queryByRole('combobox', { name: 'Sort clusters' })).toBeNull()
    expect(screen.queryByRole('checkbox', { name: /Hide unreachable/ })).toBeNull()
    expect(screen.getByRole('searchbox', { name: 'Filter clusters' })).not.toHaveAttribute('placeholder')
    act(() => useClusterListPrefs.getState().setSort('name'))
    expect(order()).toEqual(['cluster-alpha', 'cluster-mid', 'cluster-zeta'])
    act(() => useClusterListPrefs.getState().setHideUnreachable(true))
    expect(order()).toEqual(['cluster-mid', 'cluster-zeta'])
    act(() => useClusterListPrefs.setState({ sort: 'source', hideUnreachable: false }))
  })

  it('right-click opens cluster actions: tags, pin, copy, disconnect', async () => {
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
    const { t } = await setup([info('alpha', 'disconnected')], { SetClusterTags: async () => {}, DisconnectCluster: async () => {} })
    fireEvent.contextMenu(screen.getByText('alpha'))
    const menu = await screen.findByRole('menu')
    await userEvent.click(within(menu).getByRole('menuitemcheckbox', { name: 'Production' }))
    expect(t.calls).toContainEqual(['SetClusterTags', 'alpha', { production: true, readOnly: false }])

    fireEvent.contextMenu(screen.getByText('alpha'))
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Copy context name' }))
    expect(writeText).toHaveBeenCalledWith('alpha')

    fireEvent.contextMenu(screen.getByText('alpha'))
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Connect' }))
    expect(t.calls).toContainEqual(['ConnectCluster', 'alpha'])
    fireEvent.contextMenu(screen.getByText('alpha'))
    await userEvent.click(within(await screen.findByRole('menu')).getByRole('menuitem', { name: 'Disconnect' }))
    expect(t.calls).toContainEqual(['DisconnectCluster', 'alpha'])
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('expanding a cluster makes it live and renders its navigation slot; collapsing keeps it live', async () => {
    const user = userEvent.setup()
    const { t, store } = await setup([info('alpha', 'disconnected'), info('beta', 'disconnected')])
    await user.click(screen.getByRole('button', { name: 'Expand alpha' }))
    expect(t.calls).toContainEqual(['ConnectCluster', 'alpha'])
    expect(store.getState().liveClusters).toContain('alpha')
    expect(screen.getByTestId('cluster-nav-alpha')).toHaveTextContent('nav for alpha')
    expect(screen.getByRole('button', { name: 'Collapse alpha' })).toHaveAttribute('aria-expanded', 'true')

    await user.click(screen.getByRole('button', { name: 'Collapse alpha' }))
    expect(screen.queryByTestId('cluster-nav-alpha')).toBeNull()
    expect(store.getState().liveClusters).toContain('alpha')
  })

  it('gives each cluster avatar its stable colour, with the tag override winning', async () => {
    await setup([info('a', 'ready'), info('b', 'ready', { color: '#123456' })])
    const { clusterColor } = await import('./color')
    expect(screen.getByTestId('avatar-a').style.color).toBe(clusterColor('a'))
    expect(screen.getByTestId('avatar-b').style.color).toBe('rgb(18, 52, 86)')
  })

  it('is a keyboard tree: one tab stop, ↑/↓/Home/End move, →/← expand/collapse, Enter activates', async () => {
    const { t, store } = await setup([
      info('a1', 'disconnected'),
      info('a2', 'disconnected'),
      info('b1', 'disconnected', {}, { source: FOLDER, file: `${FOLDER}/b1.yaml` }),
    ])
    const tree = screen.getByRole('tree', { name: 'Local kubeconfigs' })
    const items = () => within(tree).getAllByRole('treeitem')
    const item = (name: RegExp | string) => within(tree).getByRole('treeitem', { name })
    // One tab stop.
    expect(items().filter((el) => el.tabIndex === 0)).toHaveLength(1)
    const src = item('config')
    expect(src).toHaveAttribute('tabindex', '0')
    expect(src).toHaveAttribute('aria-level', '1')
    expect(src).toHaveAttribute('aria-expanded', 'true')
    src.focus()

    fireEvent.keyDown(src, { key: 'ArrowDown' })
    expect(item(/^a1 /)).toHaveFocus()
    expect(item(/^a1 /)).toHaveAttribute('aria-level', '2')
    expect(item(/^a1 /)).toHaveAttribute('aria-expanded', 'false')
    expect(items().filter((el) => el.tabIndex === 0)).toEqual([item(/^a1 /)])

    // → expands (and makes it live), ← collapses, ← again goes to the parent.
    await act(async () => {
      fireEvent.keyDown(item(/^a1 /), { key: 'ArrowRight' })
    })
    expect(item(/^a1 /)).toHaveAttribute('aria-expanded', 'true')
    expect(t.calls).toContainEqual(['ConnectCluster', 'a1'])
    fireEvent.keyDown(item(/^a1 /), { key: 'ArrowLeft' })
    expect(item(/^a1 /)).toHaveAttribute('aria-expanded', 'false')
    // a1 is live now, so its parent is the Connected group.
    fireEvent.keyDown(item(/^a1 /), { key: 'ArrowLeft' })
    expect(item('Connected')).toHaveFocus()
    act(() => src.focus())

    // ← on an expanded source collapses it; its clusters leave the tab order.
    fireEvent.keyDown(src, { key: 'ArrowLeft' })
    expect(src).toHaveAttribute('aria-expanded', 'false')
    expect(within(tree).queryByRole('treeitem', { name: /^a2 / })).toBeNull()
    fireEvent.keyDown(src, { key: 'ArrowDown' })
    expect(item('clusters.d')).toHaveFocus()
    fireEvent.keyDown(item('clusters.d'), { key: 'ArrowUp' })
    expect(src).toHaveFocus()
    fireEvent.keyDown(src, { key: 'ArrowRight' })
    expect(src).toHaveAttribute('aria-expanded', 'true')

    fireEvent.keyDown(src, { key: 'End' })
    expect(item(/^b1 /)).toHaveFocus()
    fireEvent.keyDown(item(/^b1 /), { key: 'Home' })
    // The Connected group (holding a1) comes first.
    expect(item('Connected')).toHaveFocus()

    // Enter on a cluster activates it (connect + focus).
    act(() => item(/^a2 /).focus())
    await act(async () => {
      fireEvent.keyDown(item(/^a2 /), { key: 'Enter' })
    })
    expect(store.getState().focusedCluster).toBe('a2')
    expect(item(/^a2 /)).toHaveAttribute('aria-selected', 'true')
  })

  describe('removed contexts', () => {
    afterEach(() => vi.useRealTimers())

    it('drops a disconnected cluster from the live set and prunes it after a debounced refresh', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true })
      let list = [info('a', 'ready'), info('b', 'ready')]
      const t = createMemoryTransport({
        ListClusters: async () => list,
        ConnectCluster: async () => {},
        GetHotbar: async () => [],
      })
      const store = createClusterStore(t)
      await act(async () => {
        await store.getState().start()
      })
      render(<ClusterTree store={store} />)
      await act(async () => {
        await store.getState().activate('b')
        store.getState().setExpanded('b', true)
      })
      expect(store.getState().liveClusters).toEqual(['a', 'b'])
      const listCalls = () => t.calls.filter((c) => c[0] === 'ListClusters').length
      const before = listCalls()

      list = [info('a', 'ready')]
      act(() => {
        t.emit({ type: 'cluster-state', cluster: info('b', 'disconnected') })
        t.emit({ type: 'cluster-state', cluster: info('b', 'disconnected') })
      })
      expect(store.getState().liveClusters).toEqual(['a'])
      expect(store.getState().focusedCluster).toBeNull()
      expect(listCalls()).toBe(before)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(300)
      })
      expect(listCalls()).toBe(before + 1)
      expect(screen.queryByTestId('cluster-b')).toBeNull()
      expect(store.getState().expanded).not.toContain('b')
      expect(screen.getByTestId('cluster-a')).toBeInTheDocument()
    })
  })

  describe('GPU tooltip', () => {
    afterEach(() => useSummaryCache.setState({ byCluster: {} }))

    it('shows GPU totals per family from the last ClusterSummary, without fetching one', async () => {
      const row = (family: string, gpus: number, mig = false) => ({
        vendor: 'nvidia',
        family,
        product: '',
        mig,
        unit: mig ? 'mig-slice' : 'gpu',
        nodes: 1,
        gpus,
        allocatable: gpus,
        requested: 0,
        free: gpus,
        notReady: 0,
        cordoned: 0,
      })
      const { t, store } = await setup([info('alpha', 'ready'), info('beta', 'ready')])
      act(() => store.setState({ liveClusters: ['alpha', 'beta'] }))
      act(() =>
        useSummaryCache.getState().set('alpha', {
          totals: [],
          gpus: [row('Ada Lovelace', 24), row('Hopper', 8), row('Hopper', 2, true)],
        }),
      )
      const tip = (id: string) =>
        [...screen.getByTestId(`cluster-${id}`).querySelectorAll('[title]')].map((e) => e.getAttribute('title')).join('\n')
      expect(tip('alpha')).toMatch(/GPUs: Ada Lovelace 24 · Hopper 10 \(as of \d\d:\d\d\)/)
      expect(tip('beta')).not.toContain('GPUs:')
      expect(t.calls.some((c) => c[0] === 'ClusterSummary')).toBe(false)
    })

    it('drops a cluster summary when the cluster leaves the live set or its credentials expire', async () => {
      const sum = { totals: [], gpus: [] }
      const { t, store } = await setup([info('alpha', 'ready'), info('beta', 'ready')])
      act(() => store.setState({ liveClusters: ['alpha', 'beta'] }))
      act(() => {
        useSummaryCache.getState().set('alpha', sum)
        useSummaryCache.getState().set('beta', sum)
      })
      act(() => store.setState({ liveClusters: ['beta'] }))
      expect(useSummaryCache.getState().byCluster.alpha).toBeUndefined()
      expect(useSummaryCache.getState().byCluster.beta).toBeDefined()
      act(() => t.emit({ type: 'cluster-state', cluster: info('beta', 'auth_expired') }))
      await waitFor(() => expect(useSummaryCache.getState().byCluster.beta).toBeUndefined())
    })
  })
})
