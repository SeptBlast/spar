import { act, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { Workspace } from '@/app/Workspace'
import { usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { syncSummaryCache, useSummaryCache } from './summaryCache'

afterEach(() => useSummaryCache.setState({ byCluster: {} }))

describe('ClusterOverview on an unreachable cluster', () => {
  it('keeps the last summary under the stale banner', async () => {
    let seq = 0
    const { t, clusters } = await renderWithSpar(<Workspace />, {
      Subscribe: async () => `sub-${++seq}`,
      ClusterSummary: async () => ({
        totals: [{ name: 'cpu', allocatable: '12', capacity: '12', requested: '3', limits: '4', requestedFraction: 0.25 }],
        gpus: [],
      }),
      ListResourceTypes: async () => [],
    })
    const stop = syncSummaryCache(clusters)
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'overview' }))
    const cpu = () => screen.getByRole('group', { name: 'CPU' })
    await screen.findByRole('group', { name: 'CPU' })
    expect(within(cpu()).getByTestId('tile-value')).toHaveTextContent('12')

    act(() =>
      t.emit({
        type: 'cluster-state',
        cluster: clusterInfo('c1', { state: 'unreachable', lastReadyAt: '2026-10-20T10:00:00Z' }),
      }),
    )
    expect(screen.getByRole('status')).toHaveTextContent(/Unreachable since .* - showing cached data/)
    expect(within(cpu()).getByTestId('tile-value')).toHaveTextContent('12')
    expect(t.calls.filter((c) => c[0] === 'ClusterSummary')).toHaveLength(1)
    stop()
  })
})
