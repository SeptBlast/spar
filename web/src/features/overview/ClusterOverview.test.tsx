import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { ClusterSummary, GPUInventoryRow, ResourceLine, StorageSummary } from '@/transport/types'
import { ClusterOverview, OVERVIEW_POLL_MS } from './ClusterOverview'
import { useCollapsedSections } from './collapsedSections'
import { useSummaryCache } from './summaryCache'

const line = (name: string, capacity: string, allocatable: string, requested: string, f: number): ResourceLine => ({
  name,
  capacity,
  allocatable,
  requested,
  limits: '',
  requestedFraction: f,
})

const inv = (over: Partial<GPUInventoryRow>): GPUInventoryRow => ({
  vendor: 'nvidia',
  family: 'Ada Lovelace',
  product: 'NVIDIA-L40S',
  mig: false,
  unit: 'gpu',
  nodes: 6,
  gpus: 24,
  allocatable: 24,
  requested: 18,
  free: 2,
  notReady: 1,
  cordoned: 1,
  ...over,
})

const SUMMARY: ClusterSummary = {
  totals: [
    line('cpu', '512', '508', '200', 0.39),
    line('memory', '4Ti', '4Ti', '1Ti', 0.25),
    line('ephemeral-storage', '10Ti', '9Ti', '0', 0),
    line('pods', '1100', '1100', '300', 0.27),
    line('nvidia.com/gpu', '24', '24', '18', 0.75),
    line('nvidia.com/mig-1g.10gb', '14', '14', '10', 0.71),
  ],
  gpus: [
    inv({}),
    inv({ family: 'Hopper', product: 'NVIDIA-H100-80GB-HBM3', mig: true, unit: 'mig-slice', nodes: 1, gpus: 2, allocatable: 14, requested: 10, free: 4, notReady: 0, cordoned: 0 }),
  ],
}

const STORAGE: StorageSummary = {
  classes: [
    {
      name: 'gp3',
      provisioner: 'ebs.csi.aws.com',
      claims: 1,
      bound: 1,
      pending: 0,
      lost: 0,
      requestedBytes: 0,
      capacityBytes: 0,
      usedBytes: 0,
      usedCapacityBytes: 0,
      usedClaims: 0,
    },
  ],
  volumes: {},
}

let hidden = false
beforeEach(() => {
  hidden = false
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => (hidden ? 'hidden' : 'visible'))
  useSummaryCache.setState({ byCluster: {} })
  useCollapsedSections.setState({ closed: {} })
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

async function renderOverview(summary: () => Promise<ClusterSummary>) {
  const r = await renderWithSpar(<ClusterOverview paneId="pane-1" />, {
    ClusterSummary: summary,
    StorageSummary: async () => STORAGE,
    Subscribe: async () => 'sub-1',
  })
  act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'overview' }))
  return r
}

const summaryCalls = (calls: unknown[][]) => calls.filter((c) => c[0] === 'ClusterSummary')
const storageCalls = (calls: unknown[][]) => calls.filter((c) => c[0] === 'StorageSummary')

describe('ClusterOverview', () => {
  it('sections collapse, stay collapsed for the session, and a closed Storage is not read', async () => {
    const first = await renderOverview(async () => SUMMARY)
    expect(await screen.findByRole('region', { name: 'Provider ebs.csi.aws.com' })).toBeInTheDocument()
    expect(storageCalls(first.t.calls)).toEqual([['StorageSummary', 'c1', []]])
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    await waitFor(() => expect(storageCalls(first.t.calls)).toHaveLength(2))

    for (const name of ['GPU inventory', 'Storage', 'Totals']) {
      const toggle = screen.getByRole('button', { name })
      expect(toggle).toHaveAttribute('aria-expanded', 'true')
      await userEvent.click(toggle)
      expect(toggle).toHaveAttribute('aria-expanded', 'false')
    }
    expect(screen.queryByRole('table', { name: 'GPU inventory' })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Provider ebs.csi.aws.com' })).toBeNull()
    expect(screen.queryByRole('table', { name: 'Resources' })).toBeNull()
    first.unmount()

    const second = await renderOverview(async () => SUMMARY)
    const storage = await screen.findByRole('button', { name: 'Storage' })
    expect(storage).toHaveAttribute('aria-expanded', 'false')
    expect(await screen.findByRole('button', { name: 'Totals' })).toHaveAttribute('aria-expanded', 'false')
    expect(storageCalls(second.t.calls)).toEqual([])
    await userEvent.click(storage)
    expect(await screen.findByRole('region', { name: 'Provider ebs.csi.aws.com' })).toBeInTheDocument()
  })

  it('ClusterOverview shows GPU inventory with cordoned and NotReady counts', async () => {
    const { t } = await renderOverview(async () => SUMMARY)
    const table = await screen.findByRole('table', { name: 'GPU inventory' })
    expect(within(table).getAllByRole('columnheader').map((h) => h.textContent)).toEqual([
      'Family',
      'Product',
      'Unit',
      'Nodes',
      'GPUs',
      'Allocatable',
      'Requested',
      'Free',
      'NotReady',
      'Cordoned',
    ])
    const rows = within(table).getAllByTestId('inventory-row')
    expect(within(rows[0]).getAllByRole('cell').map((c) => c.textContent)).toEqual([
      expect.stringContaining('Ada Lovelace'),
      'L40S',
      'GPUs',
      '6',
      '24',
      '24',
      '18',
      '2',
      '1',
      '1',
    ])
    expect(rows).toHaveLength(1)
    const migTable = screen.getByRole('table', { name: 'MIG inventory' })
    expect(within(migTable).getAllByRole('columnheader').map((h) => h.textContent)).toEqual([
      'Family',
      'Product',
      'Unit',
      'Nodes',
      'GPUs',
      'Allocatable (slices)',
      'Requested (slices)',
      'Free (slices)',
      'NotReady',
      'Cordoned',
    ])
    expect(within(within(migTable).getByTestId('inventory-row')).getAllByRole('cell')[2].textContent).toBe('MIG slices')
    expect(screen.getByTestId('pill-notready')).toHaveTextContent('1 NotReady')
    expect(screen.getByTestId('pill-cordoned')).toHaveTextContent('1 Cordoned')
    for (const name of ['CPU', 'Memory', 'Ephemeral storage', 'GPUs']) {
      expect(screen.getByRole('group', { name })).toBeInTheDocument()
    }
    expect(within(screen.getByRole('group', { name: 'GPUs' })).getByTestId('tile-value')).toHaveTextContent('26')
    expect(summaryCalls(t.calls)).toEqual([['ClusterSummary', 'c1']])
    // The cache is written apart from the render; under load it can trail the table.
    await waitFor(() => expect(useSummaryCache.getState().byCluster.c1?.summary).toEqual(SUMMARY))
  })

  it('refreshes every 30s while visible, pauses while hidden, and on demand without overlapping', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let release: (() => void) | null = null
    let n = 0
    const { t } = await renderOverview(() => {
      n++
      if (n === 3) return new Promise<ClusterSummary>((res) => (release = () => res(SUMMARY)))
      return Promise.resolve(SUMMARY)
    })
    await screen.findByRole('table', { name: 'GPU inventory' })
    expect(n).toBe(1)
    await act(async () => {
      await vi.advanceTimersByTimeAsync(OVERVIEW_POLL_MS)
    })
    expect(n).toBe(2)

    act(() => {
      hidden = true
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(OVERVIEW_POLL_MS * 3)
    })
    expect(n).toBe(2)

    act(() => {
      hidden = false
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await waitFor(() => expect(n).toBe(3))
    // Call 3 is still in flight: Refresh is disabled and starts nothing.
    const refresh = screen.getByRole('button', { name: 'Refresh' })
    expect(refresh).toBeDisabled()
    await userEvent.click(refresh)
    expect(n).toBe(3)
    await act(async () => {
      release!()
    })
    await waitFor(() => expect(refresh).toBeEnabled())
    await userEvent.click(refresh)
    await waitFor(() => expect(n).toBe(4))
    expect(summaryCalls(t.calls).every((c) => c[1] === 'c1')).toBe(true)
  })

  it('never calls ClusterSummary for a cluster that is not usable', async () => {
    const { t, clusters } = await renderWithSpar(<ClusterOverview paneId="pane-1" />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      ClusterSummary: async () => SUMMARY,
      Subscribe: async () => 'sub-1',
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'overview' }))
    await act(async () => {})
    expect(summaryCalls(t.calls)).toEqual([])
    expect(screen.getByRole('button', { name: 'Refresh' })).toBeDisabled()
    // Becoming usable starts the polling.
    act(() => clusters.setState({ clusters: [clusterInfo('c1')], liveClusters: ['c1'] }))
    await waitFor(() => expect(summaryCalls(t.calls)).toEqual([['ClusterSummary', 'c1']]))
    expect(t.calls.some((c) => c[0] === 'ConnectCluster')).toBe(false)
  })

  it('shows an error and keeps the last summary when a refresh fails', async () => {
    let fail = false
    await renderOverview(async () => {
      if (fail) throw new Error('boom')
      return SUMMARY
    })
    await screen.findByRole('table', { name: 'GPU inventory' })
    fail = true
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('boom')
    expect(screen.getByRole('table', { name: 'GPU inventory' })).toBeInTheDocument()
  })

  it('uses only the live node counts once the nodes subscription has loaded', async () => {
    const cols = [
      { name: 'Name', type: 'string' },
      { name: 'Status', type: 'string' },
    ]
    const node = (name: string, status: string) => ({
      key: `c1/${name}`, uid: name, cluster: 'c1', namespace: '', name, resourceVersion: '1',
      cells: [status], status: 'ok', createdAt: '2026-10-20T00:00:00Z', labels: {},
    })
    const r = await renderWithSpar(<ClusterOverview paneId="pane-1" />, {
      ClusterSummary: async () => SUMMARY,
      Subscribe: async () => {
        setTimeout(() =>
          r.t.emit({ type: 'snapshot', subId: 'sub-n', columns: cols, rows: [node('a', 'Ready'), node('b', 'Ready')] }),
        )
        return 'sub-n'
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'overview' }))
    await waitFor(() => expect(screen.getByTestId('overview-node-count')).toHaveTextContent('2'))
    await screen.findByRole('table', { name: 'GPU inventory' })
    // The summary reports a NotReady GPU node, but the live list (newer) has none.
    expect(screen.getByTestId('pill-notready')).toHaveTextContent('0 NotReady')
    expect(screen.getByTestId('pill-cordoned')).toHaveTextContent('0 Cordoned')
  })

  it('says so when the cluster has no accelerators', async () => {
    await renderOverview(async () => ({ totals: SUMMARY.totals!.slice(0, 4), gpus: [] }))
    expect(await screen.findByText('No accelerator nodes in this cluster.')).toBeInTheDocument()
    expect(screen.getByTestId('pill-notready')).toHaveTextContent('0 NotReady')
  })
})
