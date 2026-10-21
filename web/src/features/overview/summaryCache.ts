import { create } from 'zustand'
import type { ClusterSummary } from '@/transport/types'

interface SummaryCacheState {
  /** The last ClusterSummary fetched per cluster ID (in memory only). */
  byCluster: Record<string, ClusterSummary | undefined>
  set(cluster: string, summary: ClusterSummary): void
}

/**
 * useSummaryCache keeps the last ClusterSummary per cluster, so the cluster
 * tree tooltip can show GPU totals per family (spec §6.1) without fetching:
 * only the Overview calls ClusterSummary.
 */
export const useSummaryCache = create<SummaryCacheState>()((set) => ({
  byCluster: {},
  set(cluster, summary) {
    set((s) => ({ byCluster: { ...s.byCluster, [cluster]: summary } }))
  },
}))

/**
 * gpuFamilyTotals sums physical GPUs per family of a summary, sorted by
 * family: "Ada Lovelace 24 · Hopper 10". Empty when there are none.
 */
export function gpuFamilyTotals(summary: ClusterSummary | undefined): string {
  const by = new Map<string, number>()
  for (const r of summary?.gpus ?? []) by.set(r.family, (by.get(r.family) ?? 0) + r.gpus)
  return [...by.entries()]
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
    .map(([f, n]) => `${f} ${n}`)
    .join(' · ')
}
