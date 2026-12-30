import { act, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import type { StorageSummary } from '@/transport/types'
import { useTableVolumes } from './useStorageSummary'

const volume = (usedBytes: number) => ({ usedBytes, capacityBytes: 100, availableBytes: 100 - usedBytes })
const summary = (usedBytes: number, usageError?: string): StorageSummary => ({
  classes: [],
  volumes: { 'ml/data': volume(usedBytes) },
  usageError,
})
const PVCS = { group: '', version: 'v1', resource: 'persistentvolumeclaims' }

function Probe() {
  return <output>{JSON.stringify(useTableVolumes('pane-1') ?? null)}</output>
}

const shown = () => JSON.parse(screen.getByRole('status').textContent ?? 'null')

const show = (handlers: MemoryHandlers) => renderWithSpar(<Probe />, handlers)

const calls = (all: unknown[][]) => all.filter((c) => c[0] === 'StorageSummary')

afterEach(() => vi.useRealTimers())

describe('useTableVolumes', () => {
  it('asks only for a claims table, with the pane namespaces, and polls', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { t } = await show({ StorageSummary: async () => summary(10) })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: { group: '', version: 'v1', resource: 'pods' } }))
    expect(shown()).toBeNull()
    expect(calls(t.calls)).toEqual([])

    act(() => usePanes.getState().update('pane-1', { gvr: PVCS, namespaces: ['ml'] }))
    await waitFor(() => expect(shown()).toEqual({ usage: { 'c1/ml/data': volume(10) } }))
    expect(calls(t.calls)).toEqual([['StorageSummary', 'c1', ['ml']]])
    await act(() => vi.advanceTimersByTimeAsync(30_000))
    expect(calls(t.calls)).toHaveLength(2)
  })

  it('keys each compared cluster apart and names the one with a problem', async () => {
    await show({
      ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2'), clusterInfo('c3')],
      StorageSummary: async (id) => {
        if (id === 'c3') throw new SparError('forbidden', 'no access')
        return summary(id === 'c1' ? 1 : 2, id === 'c2' ? 'nodes/proxy' : undefined)
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: PVCS, compareClusters: ['c1', 'c3', 'c2'] }))
    // One cluster failing leaves the others shown; the first problem in pane order is named.
    await waitFor(() =>
      expect(shown()).toEqual({
        usage: { 'c1/ml/data': volume(1), 'c2/ml/data': volume(2) },
        problem: { cluster: 'c3', message: 'no access' },
      }),
    )
  })

  it('names the cluster whose error it is when every compared cluster has halted', async () => {
    await show({
      ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2')],
      StorageSummary: async (id) => {
        throw new SparError('unreachable', `${id} is gone`)
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c2', view: 'resources', gvr: PVCS, compareClusters: ['c1', 'c2'] }))
    await waitFor(() => expect(shown()).toEqual({ usage: {}, problem: { cluster: 'c1', message: 'c1 is gone' } }))
  })

  it('reports a failing cluster and stops asking an unreachable one', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const { t } = await show({
      StorageSummary: async () => {
        throw new SparError('unreachable', 'gone')
      },
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: PVCS }))
    await waitFor(() => expect(shown()).toEqual({ usage: {}, problem: { cluster: 'c1', message: 'gone' } }))
    await act(() => vi.advanceTimersByTimeAsync(90_000))
    expect(calls(t.calls)).toHaveLength(1)
  })
})
