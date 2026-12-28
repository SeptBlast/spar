import { confirmLeave } from '@/features/editor/leaveGuard'
import { usePanes, MAX_PANES } from '@/state/panes'
import { toSparError, type Transport } from '@/transport/transport'
import type { GVR } from '@/transport/types'

export type CompareResult = { mode: 'merged' | 'side-by-side'; paneIds: string[] }

let groupSeq = 0

/**
 * startCompare shows one resource type across several clusters (spec
 * §4.10). It first tries one multi-cluster Subscribe: when the clusters
 * share the type's columns, pane `paneId` lists them merged (with a Cluster
 * column). The backend refuses a merge whose columns differ with `invalid`;
 * then each cluster gets its own pane (at most MAX_PANES), linked so the
 * type, namespaces and search stay in step. Other errors propagate.
 * With unsaved YAML edits, side by side asks once before changing anything
 * (leaveGuard): `paneIds` then stays empty until the user discards, and
 * nothing happens if they keep editing.
 */
export async function startCompare(
  t: Transport,
  { paneId, gvr, clusters }: { paneId: string; gvr: GVR; clusters: string[] },
): Promise<CompareResult> {
  const panes = usePanes.getState()
  const src = panes.panes.find((p) => p.id === paneId)
  const namespaces = src?.namespaces ?? []
  try {
    // A probe only: the pane subscribes itself. Its informers are shared,
    // so the pane's own Subscribe finds them warm.
    const id = await t.call('Subscribe', { clusters, gvr, namespaces, labelSelector: '', search: '' })
    void t.call('Unsubscribe', id).catch(() => {})
    panes.update(paneId, { cluster: clusters[0], gvr, compareClusters: clusters })
    return { mode: 'merged', paneIds: [paneId] }
  } catch (e) {
    if (toSparError(e).code !== 'invalid') throw e
  }

  // Side by side needs a pane per cluster; refuse rather than show a subset.
  const free = MAX_PANES - usePanes.getState().panes.length + 1
  if (clusters.length > free) {
    throw new Error(
      `These clusters' columns differ, so each needs its own pane. Close other panes or pick at most ${free} (limit ${MAX_PANES} panes).`,
    )
  }
  const ids: string[] = []
  // Several pane changes, each of which the leave guard would stop on its
  // own: ask for all of them at once.
  confirmLeave(() => {
    usePanes.getState().update(paneId, { cluster: clusters[0], gvr, compareClusters: undefined })
    ids.push(paneId)
    for (const cluster of clusters.slice(1)) {
      if (!usePanes.getState().split(ids[ids.length - 1], 'h')) break
      const id = usePanes.getState().focused
      usePanes.getState().update(id, { cluster, gvr, namespaces, compareClusters: undefined })
      ids.push(id)
    }
    // Link groups are persisted with the panes: ids must not repeat across launches.
    usePanes.getState().linkFilters(`compare-${Date.now().toString(36)}-${++groupSeq}`, ids)
    usePanes.getState().focus(paneId)
  })
  return { mode: 'side-by-side', paneIds: ids }
}

