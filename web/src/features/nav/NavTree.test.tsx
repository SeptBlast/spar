import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { useClusterStore } from '@/app/spar'
import { ClusterTree } from '@/features/catalog/ClusterTree'
import { usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ResourceType } from '@/transport/types'
import { useRefreshNav } from './discovery'
import { NavTree } from './NavTree'

function rt(group: string, resource: string, kind: string, category: string): ResourceType {
  return {
    gvr: { group, version: 'v1', resource },
    kind,
    namespaced: true,
    verbs: ['list', 'watch'],
    category,
    columns: [],
  }
}

const TYPES = [
  rt('', 'nodes', 'Node', 'Cluster'),
  rt('', 'pods', 'Pod', 'Workloads'),
  rt('apps', 'deployments', 'Deployment', 'Workloads'),
  rt('', 'configmaps', 'ConfigMap', 'Config'),
  rt('', 'namespaces', 'Namespace', 'Cluster'),
  rt('example.com', 'widgets', 'Widget', 'Custom Resources'),
]
const PODS = { group: '', version: 'v1', resource: 'pods' }

/** NavTree inside the tree role it joins in the catalog. */
function inTree(clusterId = 'c1') {
  return (
    <ul role="tree" aria-label="t">
      <li role="treeitem" aria-selected={false} aria-level={2}>
        <ul role="group">
          <NavTree clusterId={clusterId} />
        </ul>
      </li>
    </ul>
  )
}

describe('NavTree', () => {
  it('lists discovery-driven entries and opens a resource type in the focused pane', async () => {
    const { t } = await renderWithSpar(inTree(), {
      ListResourceTypes: async () => TYPES,
    })
    const item = (name: string) => screen.getByRole('treeitem', { name })
    await screen.findByRole('treeitem', { name: 'Overview' })
    expect(t.calls).toContainEqual(['ListResourceTypes', 'c1'])
    const top = within(screen.getByRole('group'))
      .getAllByRole('treeitem')
      .filter((el) => el.getAttribute('aria-level') === '3')
      .map((el) => el.getAttribute('aria-label'))
    expect(top).toEqual(['Overview', 'Applications', 'Nodes', 'Workloads', 'Config', 'Namespaces', 'Security', 'Custom Resources'])
    expect(screen.queryByRole('treeitem', { name: 'Network' })).toBeNull()

    expect(item('Workloads')).toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(within(item('Workloads')).getByText('Workloads'))
    expect(item('Workloads')).toHaveAttribute('aria-expanded', 'true')
    await userEvent.click(within(item('Pods')).getByText('Pods'))
    const pane = usePanes.getState().panes[0]
    expect(pane.cluster).toBe('c1')
    expect(pane.gvr).toEqual(PODS)
    expect(pane.view).toBe('resources')
    await waitFor(() => expect(item('Pods')).toHaveAttribute('aria-selected', 'true'))

    await userEvent.click(within(item('Overview')).getByText('Overview'))
    expect(usePanes.getState().panes[0].view).toBe('overview')
    await userEvent.click(within(item('Applications')).getByText('Applications'))
    expect(usePanes.getState().panes[0].view).toBe('applications')
    expect(item('Applications')).toHaveAttribute('aria-selected', 'true')
  })

  it('keeps expand state per cluster in the workspace store', async () => {
    await renderWithSpar(inTree(), { ListResourceTypes: async () => TYPES })
    await userEvent.click(within(await screen.findByRole('treeitem', { name: 'Workloads' })).getByText('Workloads'))
    expect(usePanes.getState().navExpanded).toEqual({ c1: ['workloads'] })
    expect(screen.getByRole('treeitem', { name: 'Pods' })).toBeInTheDocument()
    // Another cluster's state does not leak into c1; the store drives the tree.
    act(() => usePanes.setState({ navExpanded: { c2: ['workloads'] } }))
    expect(screen.queryByRole('treeitem', { name: 'Pods' })).toBeNull()
    act(() => usePanes.setState({ navExpanded: { c1: ['config'], c2: ['workloads'] } }))
    expect(screen.getByRole('treeitem', { name: 'ConfigMaps' })).toBeInTheDocument()
    // Serialisable for Task 22.
    expect(JSON.parse(JSON.stringify(usePanes.getState().navExpanded))).toEqual({ c1: ['config'], c2: ['workloads'] })
  })

  it('never calls ListResourceTypes or connects for a cluster that is not usable', async () => {
    const { t } = await renderWithSpar(inTree(), {
      ListClusters: async () => [clusterInfo('c1', { state: 'auth_expired', message: 'token expired' })],
      ListResourceTypes: async () => TYPES,
    })
    expect(await screen.findByText(/Not connected/)).toBeInTheDocument()
    expect(t.calls.some((c) => c[0] === 'ListResourceTypes' || c[0] === 'ConnectCluster')).toBe(false)
  })

  it('reports a ListResourceTypes failure inline and Retry reloads it', async () => {
    let fail = true
    const { t } = await renderWithSpar(inTree(), {
      ListResourceTypes: async () => {
        if (fail) throw JSON.stringify({ code: 'unreachable', message: 'discovery timed out' })
        return TYPES
      },
    })
    expect(await screen.findByText(/discovery timed out/)).toBeInTheDocument()
    fail = false
    await userEvent.click(screen.getByRole('button', { name: 'Retry loading resource types' }))
    expect(await screen.findByRole('treeitem', { name: 'Overview' })).toBeInTheDocument()
    expect(t.calls.filter((c) => c[0] === 'ListResourceTypes')).toHaveLength(2)
  })
})

describe('NavTree in the catalog tree', () => {
  it('joins the catalog tree: ↑/↓ move through it, → expands and enters, ← collapses and leaves, Enter opens', async () => {
    const { clusters } = await renderWithSpar(<Catalog />, {
      ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2')],
      ListResourceTypes: async () => TYPES,
      GetHotbar: async () => [],
    })
    const tree = screen.getByRole('tree', { name: 'Local kubeconfigs' })
    const item = (name: RegExp | string) => within(tree).getByRole('treeitem', { name })
    act(() => clusters.getState().setExpanded('c1', true))
    await within(tree).findByRole('treeitem', { name: 'Overview' })
    item(/^c1 /).focus()

    // → on an expanded cluster enters its navigation.
    fireEvent.keyDown(item(/^c1 /), { key: 'ArrowRight' })
    expect(item('Overview')).toHaveFocus()
    expect(item('Overview')).toHaveAttribute('tabindex', '0')
    expect(
      within(tree)
        .getAllByRole('treeitem')
        .filter((el) => el.tabIndex === 0),
    ).toHaveLength(1)
    fireEvent.keyDown(item('Overview'), { key: 'ArrowDown' })
    fireEvent.keyDown(item('Applications'), { key: 'ArrowDown' })
    fireEvent.keyDown(item('Nodes'), { key: 'ArrowDown' })
    expect(item('Workloads')).toHaveFocus()
    // → expands a folder, → again enters it.
    fireEvent.keyDown(item('Workloads'), { key: 'ArrowRight' })
    expect(item('Workloads')).toHaveAttribute('aria-expanded', 'true')
    fireEvent.keyDown(item('Workloads'), { key: 'ArrowRight' })
    expect(item('Pods')).toHaveFocus()
    expect(item('Pods')).toHaveAttribute('aria-level', '4')
    // Enter opens it in the focused pane.
    fireEvent.keyDown(item('Pods'), { key: 'Enter' })
    expect(usePanes.getState().panes[0].gvr).toEqual(PODS)
    expect(usePanes.getState().panes[0].cluster).toBe('c1')
    // ← on a leaf goes to its folder; ← on an open folder collapses it.
    fireEvent.keyDown(item('Pods'), { key: 'ArrowLeft' })
    expect(item('Workloads')).toHaveFocus()
    fireEvent.keyDown(item('Workloads'), { key: 'ArrowLeft' })
    expect(item('Workloads')).toHaveAttribute('aria-expanded', 'false')
    // ← on a top-level entry goes back to the cluster.
    fireEvent.keyDown(item('Workloads'), { key: 'ArrowLeft' })
    expect(item(/^c1 /)).toHaveFocus()
    // End reaches past the navigation to the last cluster; ↑ comes back into it.
    fireEvent.keyDown(item(/^c1 /), { key: 'End' })
    expect(item(/^c2 /)).toHaveFocus()
    fireEvent.keyDown(item(/^c2 /), { key: 'ArrowUp' })
    expect(item('Custom Resources')).toHaveFocus()
  })
})

describe('discovery refresh', () => {
  it('Refresh on the cluster node reloads discovery (new CRDs appear)', async () => {
    let types = TYPES
    const { t, clusters } = await renderWithSpar(<Catalog />, {
      ListResourceTypes: async () => types,
      GetHotbar: async () => [],
    })
    act(() => clusters.getState().setExpanded('c1', true))
    await screen.findByRole('treeitem', { name: 'Overview' })
    types = [...TYPES, rt('new.example.io', 'gadgets', 'Gadget', 'Custom Resources')]
    await userEvent.click(screen.getByRole('button', { name: 'Refresh c1 resource types' }))
    await userEvent.click(
      within(screen.getByRole('treeitem', { name: 'Custom Resources' })).getByText('Custom Resources'),
    )
    expect(await screen.findByRole('treeitem', { name: 'new.example.io' })).toBeInTheDocument()
    expect(t.calls.filter((c) => c[0] === 'ListResourceTypes')).toHaveLength(2)
    // R on the cluster row does the same.
    const c1 = screen.getByRole('treeitem', { name: /^c1 / })
    await act(async () => {
      fireEvent.keyDown(c1, { key: 'r' })
    })
    expect(t.calls.filter((c) => c[0] === 'ListResourceTypes')).toHaveLength(3)
  })

  it('collapsing and re-expanding a cluster reuses its loaded discovery', async () => {
    const { t, clusters } = await renderWithSpar(<Catalog />, {
      ListResourceTypes: async () => TYPES,
      GetHotbar: async () => [],
    })
    act(() => clusters.getState().setExpanded('c1', true))
    await screen.findByRole('treeitem', { name: 'Overview' })
    act(() => clusters.getState().setExpanded('c1', false))
    act(() => clusters.getState().setExpanded('c1', true))
    await screen.findByRole('treeitem', { name: 'Overview' })
    expect(t.calls.filter((c) => c[0] === 'ListResourceTypes')).toHaveLength(1)
  })
})

/** The real catalog with NavTree in its navigation slot. */
function Catalog() {
  const store = useClusterStore()
  const refreshNav = useRefreshNav()
  return <ClusterTree store={store} renderNav={(id) => <NavTree clusterId={id} />} onRefreshNav={refreshNav} />
}
