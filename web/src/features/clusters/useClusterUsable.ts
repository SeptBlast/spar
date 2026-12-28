import { useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { isUsable, isViewable } from './clusterStore'

/** useClusterUsable is isUsable for one cluster, reactive. */
export function useClusterUsable(id: string | null | undefined): boolean {
  return useStore(useClusterStore(), (s) => isUsable(s, id))
}

/** useClusterViewable is isViewable for one cluster, reactive. */
export function useClusterViewable(id: string | null | undefined): boolean {
  return useStore(useClusterStore(), (s) => isViewable(s, id))
}

/**
 * useSubscriptionClusters says which of `ids` the subscription identified by
 * `key` may cover now (empty: subscribe to nothing). Usable clusters always;
 * a stale one only while the same subscription already covered it, so its
 * cached rows stay without a new call to it. `epoch` changes when such a
 * cluster recovers: subscribe again then.
 */
export function useSubscriptionClusters(ids: readonly string[], key: string | null): { ids: string[]; epoch: number } {
  const store = useClusterStore()
  const status = useStore(store, (s) =>
    JSON.stringify(ids.map((id) => (isUsable(s, id) ? 2 : isViewable(s, id) ? 1 : 0))),
  )
  const epoch = useStore(store, (s) => ids.reduce((n, id) => n + (s.recoveries[id] ?? 0), 0))
  const [held, setHeld] = useState<{ key: string | null; ids: string }>({ key: null, ids: '[]' })
  const kept = held.key === key ? (JSON.parse(held.ids) as string[]) : []
  const ranks = JSON.parse(status) as number[]
  const next = key === null ? [] : ids.filter((id, i) => ranks[i] === 2 || (ranks[i] === 1 && kept.includes(id)))
  const json = JSON.stringify(next)
  if (held.key !== key || held.ids !== json) setHeld({ key, ids: json })
  return { ids: next, epoch }
}
