import { useCallback, useEffect } from 'react'
import { useStore } from 'zustand'
import { createStore, type StoreApi } from 'zustand/vanilla'
import { useClusterStore, useTransport } from '@/app/spar'
import { isUsable } from '@/features/clusters/clusterStore'
import { toSparError, type SparError, type Transport } from '@/transport/transport'
import type { GVR, ResourceType } from '@/transport/types'

/**
 * Discovery (ListResourceTypes) per cluster, shared by the navigation tree
 * and the pane's resource-type check so a cluster is listed once. Loads only
 * happen through useDiscovery while a cluster is usable, or through an
 * explicit reload (Retry, Refresh).
 */
export interface DiscoveryEntry {
  types: ResourceType[] | null
  error: SparError | null
  loading: boolean
}

interface DiscoveryState {
  byCluster: Record<string, DiscoveryEntry | undefined>
  /** Load unless loaded or loading; `force` reloads (Retry, Refresh). */
  load(cluster: string, force?: boolean): void
  /** Forget a cluster's result (it is no longer usable). */
  invalidate(cluster: string): void
}

type DiscoveryStore = StoreApi<DiscoveryState>

function createDiscoveryStore(transport: Transport): DiscoveryStore {
  // Latest request per cluster; older responses are dropped.
  const seq = new Map<string, number>()
  return createStore<DiscoveryState>()((set, get) => {
    const put = (cluster: string, e: DiscoveryEntry) => set((s) => ({ byCluster: { ...s.byCluster, [cluster]: e } }))
    return {
      byCluster: {},
      load(cluster, force = false) {
        const cur = get().byCluster[cluster]
        if (cur && !force && (cur.loading || cur.types)) return
        const n = (seq.get(cluster) ?? 0) + 1
        seq.set(cluster, n)
        put(cluster, { types: cur?.types ?? null, error: null, loading: true })
        transport.call('ListResourceTypes', cluster).then(
          (types) => seq.get(cluster) === n && put(cluster, { types: types ?? [], error: null, loading: false }),
          (e: unknown) =>
            seq.get(cluster) === n && put(cluster, { types: null, error: toSparError(e), loading: false }),
        )
      },
      invalidate(cluster) {
        if (!get().byCluster[cluster]) return
        seq.set(cluster, (seq.get(cluster) ?? 0) + 1)
        set((s) => {
          const next = { ...s.byCluster }
          delete next[cluster]
          return { byCluster: next }
        })
      },
    }
  })
}

const stores = new WeakMap<Transport, DiscoveryStore>()

/** discoveryStore is the discovery cache of one transport (one app). */
export function discoveryStore(transport: Transport): DiscoveryStore {
  let s = stores.get(transport)
  if (!s) {
    s = createDiscoveryStore(transport)
    stores.set(transport, s)
  }
  return s
}

export function useDiscoveryStore(): DiscoveryStore {
  return discoveryStore(useTransport())
}

/**
 * useDiscovery returns a cluster's discovery, loading it while the cluster
 * is usable. It never connects; an unusable cluster's result is dropped so
 * a reconnect lists afresh.
 */
export function useDiscovery(cluster: string | null, usable: boolean): DiscoveryEntry | undefined {
  const store = useDiscoveryStore()
  const entry = useStore(store, (s) => (cluster ? s.byCluster[cluster] : undefined))
  useEffect(() => {
    if (!cluster) return
    if (usable) store.getState().load(cluster)
    else store.getState().invalidate(cluster)
  }, [store, cluster, usable])
  return usable ? entry : undefined
}

/**
 * servedGVR maps a pane's resource type onto a cluster's discovery: the
 * same GVR, the same group/resource at the served version, or null when
 * the cluster does not serve it.
 */
export function servedGVR(types: ResourceType[], gvr: GVR): GVR | null {
  let other: GVR | null = null
  for (const t of types) {
    if (t.gvr.group !== gvr.group || t.gvr.resource !== gvr.resource) continue
    if (t.gvr.version === gvr.version) return gvr
    other ??= t.gvr
  }
  return other
}

/** useRefreshNav reloads a cluster's discovery (new CRDs), if it is usable. */
export function useRefreshNav(): (clusterId: string) => void {
  const store = useDiscoveryStore()
  const clusters = useClusterStore()
  return useCallback(
    (id: string) => {
      if (isUsable(clusters.getState(), id)) store.getState().load(id, true)
    },
    [store, clusters],
  )
}
