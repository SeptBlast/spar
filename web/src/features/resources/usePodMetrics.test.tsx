import { act, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { usePanes } from '@/state/panes'
import { fakeLayout, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { ColumnHeader, Row } from '@/transport/types'
import { ResourceTable } from './ResourceTable'
import { METRICS_POLL_MS, useTableMetrics } from './usePodMetrics'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const cols: ColumnHeader[] = [
  { name: 'Name', type: 'string' },
  { name: 'Namespace', type: 'string' },
  { name: 'Restarts', type: 'integer' },
]
const row = (name: string): Row => ({
  key: `c1/${name}`,
  uid: name,
  cluster: 'c1',
  namespace: 'shop',
  name,
  resourceVersion: '1',
  cells: ['0'],
  status: 'ok',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
})
const state = applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 's', columns: cols, rows: [row('a'), row('b'), row('c')] })

function PodTable() {
  const metrics = useTableMetrics('pane-1')
  return <ResourceTable paneId="pane-1" state={state} onSelect={() => {}} metrics={metrics} />
}

const cellOf = (name: string, header: string) => {
  const headers = screen.getAllByRole('columnheader').map((h) => h.textContent)
  const i = headers.indexOf(header)
  const r = screen.getAllByTestId('resource-row').find((x) => x.textContent?.includes(name))!
  return within(r).getAllByRole('cell')[i].textContent
}

fakeLayout()

let hidden = false
beforeEach(() => {
  hidden = false
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => (hidden ? 'hidden' : 'visible'))
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('useTableMetrics', () => {
  it('metrics columns empty with notice when not_found', async () => {
    const calls: unknown[][] = []
    await renderWithSpar(<PodTable />, {
      PodMetrics: async (...a) => {
        calls.push(a)
        throw new SparError('not_found', 'metrics-server is not installed')
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS }))
    expect(await screen.findByText(/metrics-server is not installed/)).toBeInTheDocument()
    expect(cellOf('a', 'CPU')).toBe('')
    expect(cellOf('a', 'Memory')).toBe('')
    expect(calls[0]).toEqual(['c1', []])
  })

  it('fills CPU and Memory, sorts them numerically and polls every 30s while visible', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let n = 0
    await renderWithSpar(<PodTable />, {
      PodMetrics: async () => {
        n++
        return {
          'shop/a': { cpu: '1500m', memory: '900Mi' },
          'shop/b': { cpu: '250m', memory: '2Gi' },
          'shop/c': { cpu: '2000m', memory: '128Mi' },
        }
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, namespaces: ['shop'] }))
    await vi.waitFor(() => expect(cellOf('a', 'CPU')).toBe('1500m'))
    expect(cellOf('b', 'Memory')).toBe('2Gi')
    expect(n).toBe(1)

    // Numeric sort, not lexical ("2000m" < "250m" as text).
    act(() => usePanes.getState().update('pane-1', { sort: { column: 'CPU', desc: false } }))
    const names = () => screen.getAllByTestId('resource-row').map((r) => within(r).getAllByRole('cell')[1].textContent)
    expect(names()).toEqual(['b', 'a', 'c'])
    act(() => usePanes.getState().update('pane-1', { sort: { column: 'Memory', desc: true } }))
    expect(names()).toEqual(['b', 'a', 'c'])

    await act(async () => {
      await vi.advanceTimersByTimeAsync(METRICS_POLL_MS)
    })
    expect(n).toBe(2)

    // Hidden window: no polling until visible again.
    hidden = true
    act(() => document.dispatchEvent(new Event('visibilitychange')))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3 * METRICS_POLL_MS)
    })
    expect(n).toBe(2)
    hidden = false
    act(() => document.dispatchEvent(new Event('visibilitychange')))
    await vi.waitFor(() => expect(n).toBe(3))
  })

  it('shows a permission notice when pod metrics are forbidden', async () => {
    await renderWithSpar(<PodTable />, {
      PodMetrics: async () => {
        throw new SparError('forbidden', 'pods.metrics.k8s.io is forbidden')
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS }))
    expect(await screen.findByText('No permission to read pod metrics')).toBeInTheDocument()
  })

  it('never overlaps polls and drops responses older than the latest request', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const pending: ((u: Record<string, { cpu: string; memory: string }>) => void)[] = []
    let inFlight = 0
    let maxInFlight = 0
    await renderWithSpar(<PodTable />, {
      PodMetrics: () =>
        new Promise((resolve) => {
          inFlight++
          maxInFlight = Math.max(maxInFlight, inFlight)
          pending.push((u) => {
            inFlight--
            resolve(u)
          })
        }),
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS }))
    await vi.waitFor(() => expect(pending).toHaveLength(1))
    // A slow call: ticks while it is in flight start no new call.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(3 * METRICS_POLL_MS)
    })
    expect(pending).toHaveLength(1)
    expect(maxInFlight).toBe(1)

    // A namespace change starts a new request; the old one answers late.
    act(() => usePanes.getState().update('pane-1', { namespaces: ['shop'] }))
    await vi.waitFor(() => expect(pending).toHaveLength(2))
    await act(async () => pending[1]({ 'shop/a': { cpu: '100m', memory: '1Mi' } }))
    await act(async () => pending[0]({ 'shop/a': { cpu: '999m', memory: '9Mi' } }))
    expect(cellOf('a', 'CPU')).toBe('100m')
    // The next poll is scheduled only after the call settled.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(METRICS_POLL_MS)
    })
    expect(pending).toHaveLength(3)
  })

  it('never calls PodMetrics for a cluster that is not usable or a non-Pods table', async () => {
    const handler = vi.fn(async () => ({}))
    const { clusters } = await renderWithSpar(<PodTable />, { PodMetrics: handler })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: { group: 'apps', version: 'v1', resource: 'deployments' } }))
    act(() => clusters.setState({ liveClusters: [] }))
    act(() => usePanes.getState().update('pane-1', { gvr: PODS }))
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20))
    })
    expect(handler).not.toHaveBeenCalled()
  })
})
