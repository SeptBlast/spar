import { create } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import type { ClusterSummary } from '@/transport/types'

/** One cached summary and when it was fetched. */
export interface CachedSummary {
  summary: ClusterSummary
  at: Date
}

interface SummaryCacheState {
  /** The last ClusterSummary fetched per cluster ID (in memory only). */
  byCluster: Record<string, CachedSummary | undefined>
  set(cluster: string, summary: ClusterSummary, at?: Date): void
  drop(cluster: string): void
}

/**
 * useSummaryCache keeps the last ClusterSummary per cluster, so the cluster
 * tree and hotbar tooltips can show GPU totals per family (spec §6.1)
 * without fetching: only the Overview calls ClusterSummary. Entries are
 * dropped when the cluster leaves the live set or its connection ends (see
 * syncSummaryCache), so a tooltip never shows numbers from a lost session.
 * A stale cluster (unreachable, data still on screen) keeps its entry.
 */
export const useSummaryCache = create<SummaryCacheState>()((set) => ({
  byCluster: {},
  set(cluster, summary, at = new Date()) {
    set((s) => ({ byCluster: { ...s.byCluster, [cluster]: { summary, at } } }))
  },
  drop(cluster) {
    set((s) => {
      if (!(cluster in s.byCluster)) return {}
      const next = { ...s.byCluster }
      delete next[cluster]
      return { byCluster: next }
    })
  },
}))

const GONE = new Set(['auth_expired', 'disconnected', 'unreachable'])

/**
 * syncSummaryCache drops a cluster's cached summary whenever it is not live
 * or its state is auth_expired, disconnected or unreachable without being
 * stale. Returns an unsubscribe.
 */
export function syncSummaryCache(store: ClusterStore): () => void {
  const prune = () => {
    const s = store.getState()
    for (const id of Object.keys(useSummaryCache.getState().byCluster)) {
      const st = s.clusters.find((c) => c.id === id)?.state
      if (!s.liveClusters.includes(id) || !st || (GONE.has(st) && !s.stale[id])) useSummaryCache.getState().drop(id)
    }
  }
  prune()
  return store.subscribe(prune)
}

const two = (n: number) => String(n).padStart(2, '0')

/**
 * gpuTooltip is the tooltip line of a cached summary: physical GPUs per
 * family, sorted by family, and when it was fetched:
 * "GPUs: Ada Lovelace 24 · Hopper 10 (as of 14:05)". Empty when none.
 */
export function gpuTooltip(cached: CachedSummary | undefined): string {
  const by = new Map<string, number>()
  for (const r of cached?.summary.gpus ?? []) by.set(r.family, (by.get(r.family) ?? 0) + r.gpus)
  if (!cached || by.size === 0) return ''
  const totals = [...by.entries()]
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([f, n]) => `${f} ${n}`)
    .join(' · ')
  return `GPUs: ${totals} (as of ${two(cached.at.getHours())}:${two(cached.at.getMinutes())})`
}
