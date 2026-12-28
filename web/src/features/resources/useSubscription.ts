import { useEffect, useMemo, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { useSubscriptionClusters } from '@/features/clusters/useClusterUsable'
import { applyEvent, EMPTY_ROWS, type RowState } from '@/state/rows'
import { usePane } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { DeltaEvent, Query, ResyncEvent, SnapshotEvent, SparEvent } from '@/transport/types'

type RowEvent = SnapshotEvent | ResyncEvent | DeltaEvent

function isRowEvent(e: SparEvent): e is RowEvent {
  return e.type === 'snapshot' || e.type === 'resync' || e.type === 'delta'
}

/** acceptsEvent is the subscription filter: row events for `subId` only. */
export function acceptsEvent(subId: string, e: SparEvent): e is RowEvent {
  return isRowEvent(e) && e.subId === subId
}

/**
 * Row events that arrive while Subscribe is in flight are buffered until the
 * id is known (the backend emits the snapshot before Subscribe returns).
 * Events for other subscriptions are buffered too, so cap the buffer.
 */
const MAX_BUFFERED = 10_000

/**
 * bufferEvent appends `e` to the pre-resolve buffer, in place, and returns
 * it (cheap per event; the buffer is private to one subscribe). A snapshot or
 * resync supersedes earlier buffered events of its subscription, so each
 * subscription holds at most one snapshot. When full, the oldest delta is
 * evicted; snapshots are never evicted, so a subscription's own snapshot
 * survives any flood of other subscriptions' deltas.
 */
export function bufferEvent(buf: SparEvent[], e: SparEvent, max = MAX_BUFFERED): SparEvent[] {
  const next =
    e.type === 'snapshot' || e.type === 'resync'
      ? buf.filter((b) => !(isRowEvent(b) && b.subId === e.subId))
      : buf
  next.push(e)
  while (next.length > max) {
    const i = next.findIndex((b) => b.type === 'delta')
    if (i < 0) break
    next.splice(i, 1)
  }
  return next
}

export interface Subscription {
  state: RowState
  error: SparError | null
  /** True from Subscribe until the first snapshot is applied (or an error). */
  loading: boolean
}

const IDLE: Subscription = { state: EMPTY_ROWS, error: null, loading: false }

/**
 * useSubscription keeps a live table subscription for `q` (null means none)
 * over its clusters that are live and ready, plus the cached rows of ones
 * that turned unreachable (useSubscriptionClusters).
 * It subscribes on mount and whenever the query's value changes, and
 * unsubscribes on cleanup, including a Subscribe that resolves after the
 * component went away (StrictMode double mount, fast query changes).
 */
export function useSubscription(q: Query | null): Subscription {
  const transport = useTransport()
  // Never subscribe to a cluster that is not live and ready (spec: Spar
  // contacts a cluster only on a user action).
  const { ids, epoch } = useSubscriptionClusters(q?.clusters ?? [], q ? JSON.stringify(q) : null)
  // Resubscribe on value changes only, not on every new query object.
  const key = q && ids.length > 0 ? JSON.stringify({ ...q, clusters: ids }) : null
  const [current, setCurrent] = useState<{ key: string | null } & Subscription>({ key: null, ...IDLE })

  useEffect(() => {
    if (key === null) return
    const query = JSON.parse(key) as Query
    let cancelled = false
    let id: string | null = null
    let state = EMPTY_ROWS
    let synced = false
    let buffer: SparEvent[] = []

    const apply = (e: RowEvent) => {
      state = applyEvent(state, e)
      if (e.type !== 'delta') synced = true
    }

    const off = transport.onEvent((e) => {
      if (cancelled || !isRowEvent(e)) return
      if (id === null) {
        buffer = bufferEvent(buffer, e)
        return
      }
      if (e.subId !== id) return
      apply(e)
      setCurrent({ key, state, error: null, loading: !synced })
    })

    transport.call('Subscribe', query).then(
      (subId) => {
        if (cancelled) {
          transport.call('Unsubscribe', subId).catch(() => {})
          return
        }
        id = subId
        for (const e of buffer) if (acceptsEvent(subId, e)) apply(e)
        buffer = []
        setCurrent({ key, state, error: null, loading: !synced })
      },
      (err: unknown) => {
        buffer = []
        if (!cancelled) setCurrent({ key, state: EMPTY_ROWS, error: toSparError(err), loading: false })
      },
    )

    return () => {
      cancelled = true
      off()
      if (id !== null) transport.call('Unsubscribe', id).catch(() => {})
    }
  }, [transport, key, epoch])

  // State from a previous query is never shown for the current one.
  if (key === null) return IDLE
  if (current.key !== key) return { ...IDLE, loading: true }
  return { state: current.state, error: current.error, loading: current.loading }
}

/** The core/v1 GVR of a resource, e.g. namespaces. */
export const NAMESPACES_GVR = { group: '', version: 'v1', resource: 'namespaces' } as const

/**
 * usePaneCluster resolves the cluster a pane shows: its own `cluster`, or
 * the rail's focused cluster while the pane is not pinned to one.
 */
export function usePaneCluster(paneId: string): string | null {
  const pane = usePane(paneId)
  const focused = useStore(useClusterStore(), (s) => s.focusedCluster)
  return pane?.cluster || focused || null
}

/** usePaneQuery builds the table Query for a pane, or null if incomplete. */
export function usePaneQuery(paneId: string): Query | null {
  const pane = usePane(paneId)
  const cluster = usePaneCluster(paneId)
  const gvr = pane?.gvr ?? null
  const namespaces = pane?.namespaces
  const labelSelector = pane?.labelSelector ?? ''
  const search = pane?.search ?? ''
  const compare = pane?.compareClusters
  return useMemo(() => {
    if (!gvr || !cluster) return null
    // Merged compare mode lists several clusters in one subscription.
    const clusters = compare && compare.length > 1 ? compare : [cluster]
    return { clusters, gvr, namespaces: namespaces ?? [], labelSelector, search }
  }, [gvr, namespaces, labelSelector, search, cluster, compare])
}

/**
 * useNamespaceOptions lists the namespaces of a pane's cluster from a live
 * `namespaces` subscription. Without permission to list namespaces it falls
 * back to the cluster's default namespace and reports `restricted`.
 */
export function useNamespaceOptions(paneId: string): { options: string[]; restricted: boolean } {
  const cluster = usePaneCluster(paneId)
  const defaultNs = useStore(useClusterStore(), (s) => s.clusters.find((c) => c.id === cluster)?.defaultNamespace)
  const q = useMemo<Query | null>(
    () =>
      cluster
        ? { clusters: [cluster], gvr: { ...NAMESPACES_GVR }, namespaces: [], labelSelector: '', search: '' }
        : null,
    [cluster],
  )
  const { state, error } = useSubscription(q)
  return useMemo(() => {
    if (error?.code === 'forbidden') return { options: [defaultNs || 'default'], restricted: true }
    const names = [...state.byKey.values()].map((r) => r.name).sort((a, b) => a.localeCompare(b))
    return { options: names, restricted: false }
  }, [state, error, defaultNs])
}

/** usePaneSubscription is the live table subscription of a pane. */
export function usePaneSubscription(paneId: string): Subscription {
  return useSubscription(usePaneQuery(paneId))
}
