import { create } from 'zustand'
import type { ClusterInfo } from '@/transport/types'
import { friendlyName, PROVIDER_LABEL } from './names'

export type ClusterSort = 'source' | 'name'

/**
 * useClusterListPrefs holds how cluster lists are ordered and filtered
 * (Settings → General); the catalog and the workspace's cluster picker both
 * follow it. Saved with the workspace layout.
 */
export const useClusterListPrefs = create<{
  sort: ClusterSort
  hideUnreachable: boolean
  setSort(sort: ClusterSort): void
  setHideUnreachable(hide: boolean): void
}>()((set) => ({
  sort: 'source',
  hideUnreachable: false,
  setSort: (sort) => set({ sort }),
  setHideUnreachable: (hideUnreachable) => set({ hideUnreachable }),
}))

/** matchesQuery is the search box rule: name (raw or friendly) or provider. */
export function matchesQuery(c: ClusterInfo, q: string): boolean {
  if (!q) return true
  return (
    c.name.toLowerCase().includes(q) ||
    friendlyName(c).title.toLowerCase().includes(q) ||
    c.provider.includes(q) ||
    PROVIDER_LABEL[c.provider].toLowerCase().includes(q)
  )
}

/**
 * visibleClusters applies the search, the hide-unreachable preference
 * (never hiding a live cluster) and the sort.
 */
export function visibleClusters(
  clusters: ClusterInfo[],
  opts: { query: string; sort: ClusterSort; hideUnreachable: boolean; live: ReadonlySet<string> },
): ClusterInfo[] {
  const q = opts.query.trim().toLowerCase()
  const shown = clusters.filter(
    (c) => matchesQuery(c, q) && !(opts.hideUnreachable && c.state === 'unreachable' && !opts.live.has(c.id)),
  )
  return opts.sort === 'name' ? [...shown].sort((a, b) => friendlyName(a).title.localeCompare(friendlyName(b).title)) : shown
}
