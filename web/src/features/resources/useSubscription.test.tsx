import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { describe, expect, it } from 'vitest'
import { SparProvider } from '@/app/SparContext'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { clusterInfo } from '@/test/spar'
import { createMemoryTransport, type MemoryTransport } from '@/transport/memory'
import type { Query, Row } from '@/transport/types'
import { useSubscription } from './useSubscription'

function row(name: string): Row {
  return {
    key: `c1/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'default',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

const pods: Query = {
  clusters: ['c1'],
  gvr: { group: '', version: 'v1', resource: 'pods' },
  namespaces: [],
  labelSelector: '',
  search: '',
}

/**
 * A transport whose Subscribe behaves like the backend: it emits the
 * snapshot *before* the call resolves with the new id.
 */
function backendLike() {
  let seq = 0
  let t: MemoryTransport
  t = createMemoryTransport({
    Subscribe: async (q) => {
      const id = `sub-${++seq}`
      t.emit({
        type: 'snapshot',
        subId: id,
        columns: [{ name: 'Name', type: 'string' }],
        rows: [row(`${q.gvr.resource}-${id}`)],
      })
      return id
    },
    Unsubscribe: async () => {},
  })
  return t
}

function wrapperFor(t: MemoryTransport) {
  const clusters = createClusterStore(t)
  // Subscriptions run only for live, ready clusters.
  clusters.setState({ clusters: [clusterInfo('c1')], liveClusters: ['c1'], loaded: true })
  return ({ children }: { children: ReactNode }) => (
    <SparProvider transport={t} clusters={clusters}>
      {children}
    </SparProvider>
  )
}

const calls = (t: MemoryTransport, m: string) => t.calls.filter((c) => c[0] === m).map((c) => c[1])

describe('useSubscription', () => {
  it('applies a snapshot that arrives before Subscribe resolves', async () => {
    const t = backendLike()
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(result.current.state.order).toEqual(['c1/pods-sub-1']))
    expect(result.current.error).toBeNull()
  })

  it('applies deltas for its subId and ignores other subIds', async () => {
    const t = backendLike()
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(result.current.state.order).toHaveLength(1))
    act(() => t.emit({ type: 'delta', subId: 'sub-99', added: [row('foreign')] }))
    act(() => t.emit({ type: 'delta', subId: 'sub-1', added: [row('mine')] }))
    expect(result.current.state.order).toEqual(['c1/mine', 'c1/pods-sub-1'])
  })

  it('survives the StrictMode double mount with exactly one live subscription', async () => {
    const t = backendLike()
    const { result, unmount } = renderHook(() => useSubscription(pods), {
      wrapper: wrapperFor(t),
      reactStrictMode: true,
    })
    await waitFor(() => expect(calls(t, 'Unsubscribe')).toEqual(['sub-1']))
    await waitFor(() => expect(result.current.state.order).toEqual(['c1/pods-sub-2']))
    expect(calls(t, 'Subscribe')).toHaveLength(2)
    // Events for the discarded first subscription do nothing.
    act(() => t.emit({ type: 'delta', subId: 'sub-1', added: [row('stale')] }))
    expect(result.current.state.order).toEqual(['c1/pods-sub-2'])
    unmount()
    expect(calls(t, 'Unsubscribe')).toEqual(['sub-1', 'sub-2'])
  })

  it('unsubscribes when the query changes and starts from the new snapshot', async () => {
    const t = backendLike()
    const { result, rerender } = renderHook(({ q }) => useSubscription(q), {
      wrapper: wrapperFor(t),
      initialProps: { q: pods as Query | null },
    })
    await waitFor(() => expect(result.current.state.order).toEqual(['c1/pods-sub-1']))
    // An equal query (new object) does not resubscribe.
    rerender({ q: { ...pods } })
    expect(calls(t, 'Subscribe')).toHaveLength(1)
    rerender({ q: { ...pods, gvr: { group: 'apps', version: 'v1', resource: 'deployments' } } })
    await waitFor(() => expect(result.current.state.order).toEqual(['c1/deployments-sub-2']))
    expect(calls(t, 'Unsubscribe')).toEqual(['sub-1'])
    rerender({ q: null })
    expect(calls(t, 'Unsubscribe')).toEqual(['sub-1', 'sub-2'])
    expect(result.current.state.order).toEqual([])
  })

  it('unsubscribes a subscription that resolves after unmount', async () => {
    let resolve: (id: string) => void = () => {}
    const t = createMemoryTransport({
      Subscribe: () => new Promise<string>((r) => (resolve = r)),
      Unsubscribe: async () => {},
    })
    const { unmount } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(calls(t, 'Subscribe')).toHaveLength(1))
    unmount()
    await act(async () => resolve('sub-late'))
    expect(calls(t, 'Unsubscribe')).toEqual(['sub-late'])
  })

  it('surfaces a Subscribe error as a SparError', async () => {
    const t = createMemoryTransport({
      Subscribe: async () => {
        throw JSON.stringify({ code: 'forbidden', message: 'pods is forbidden' })
      },
    })
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(result.current.error?.code).toBe('forbidden'))
    expect(result.current.error?.message).toBe('pods is forbidden')
  })

  it('is loading until the first snapshot is applied, even after Subscribe resolves', async () => {
    let resolve: (id: string) => void = () => {}
    const t = createMemoryTransport({
      Subscribe: () => new Promise<string>((r) => (resolve = r)),
      Unsubscribe: async () => {},
    })
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    expect(result.current.loading).toBe(true)
    // Let the memory transport invoke the handler, then resolve it.
    await act(async () => {})
    await act(async () => {
      resolve('sub-1')
      await new Promise((r) => setTimeout(r, 0))
    })
    expect(result.current.loading).toBe(true)
    act(() => t.emit({ type: 'snapshot', subId: 'sub-1', rows: [row('a')] }))
    expect(result.current.loading).toBe(false)
    expect(result.current.state.order).toEqual(['c1/a'])
  })

  it('is not loading without a query or after an error', async () => {
    const t = createMemoryTransport({
      Subscribe: async () => {
        throw JSON.stringify({ code: 'forbidden', message: 'no' })
      },
    })
    const idle = renderHook(() => useSubscription(null), { wrapper: wrapperFor(t) })
    expect(idle.result.current.loading).toBe(false)
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(result.current.error).not.toBeNull())
    expect(result.current.loading).toBe(false)
  })

  it('keeps its own snapshot when other subscriptions flood the buffer before resolve', async () => {
    let resolve: (id: string) => void = () => {}
    const t = createMemoryTransport({
      Subscribe: () => new Promise<string>((r) => (resolve = r)),
      Unsubscribe: async () => {},
    })
    const { result } = renderHook(() => useSubscription(pods), { wrapper: wrapperFor(t) })
    await waitFor(() => expect(calls(t, 'Subscribe')).toHaveLength(1))
    // A flood that fills the buffer both before and after our snapshot.
    for (let i = 0; i < 10_050; i++) t.emit({ type: 'delta', subId: 'sub-other', removed: [`k${i}`] })
    t.emit({ type: 'snapshot', subId: 'sub-mine', rows: [row('mine')] })
    for (let i = 0; i < 10_050; i++) t.emit({ type: 'delta', subId: 'sub-other', removed: [`j${i}`] })
    await act(async () => resolve('sub-mine'))
    expect(result.current.state.order).toEqual(['c1/mine'])
    expect(result.current.loading).toBe(false)
  })
})

describe('useSubscription connect gate', () => {
  it('does not subscribe while the cluster is not live and ready', async () => {
    const t = backendLike()
    const clusters = createClusterStore(t)
    clusters.setState({ clusters: [clusterInfo('c1', { state: 'disconnected' })], liveClusters: [], loaded: true })
    const wrapper = ({ children }: { children: ReactNode }) => (
      <SparProvider transport={t} clusters={clusters}>
        {children}
      </SparProvider>
    )
    const { result } = renderHook(() => useSubscription(pods), { wrapper })
    expect(result.current.loading).toBe(false)
    expect(t.calls.some((c) => c[0] === 'Subscribe')).toBe(false)
    act(() => clusters.setState({ clusters: [clusterInfo('c1')], liveClusters: ['c1'] }))
    await waitFor(() => expect(t.calls.some((c) => c[0] === 'Subscribe')).toBe(true))
  })
})
