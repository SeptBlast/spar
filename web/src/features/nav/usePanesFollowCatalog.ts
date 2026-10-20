import { useEffect } from 'react'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { usePanes } from '@/state/panes'

/**
 * usePanesFollowCatalog keeps the focused pane on the cluster the user
 * focuses in the catalog. Opening a navigation entry pins the pane to its
 * cluster (spec §6.4); a later click on another cluster in the catalog
 * moves the pane there, as it did before the pane was pinned.
 */
export function usePanesFollowCatalog(store: ClusterStore) {
  useEffect(
    () =>
      store.subscribe((s, prev) => {
        const id = s.focusedCluster
        if (!id || id === prev.focusedCluster) return
        const { panes, focused, update } = usePanes.getState()
        const pane = panes.find((p) => p.id === focused)
        if (pane?.cluster && pane.cluster !== id) update(focused, { cluster: id })
      }),
    [store],
  )
}
