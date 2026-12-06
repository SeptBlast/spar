import { useEffect } from 'react'
import { useStore } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePaneCluster } from '@/features/resources/useSubscription'
import { sameGVR } from '@/features/nav/navModel'
import { usePane, usePanes } from '@/state/panes'
import { servedGVR, useDiscovery } from './discovery'

/**
 * usePanesFollowCatalog moves the focused pane to a cluster the user
 * explicitly activates in the catalog or hotbar (clusterStore.activation),
 * unless the pane is locked. Plain focus changes (background connects,
 * pane-focus sync) never move a pane. A pane that is not pinned to a
 * cluster already follows the focused cluster.
 */
export function usePanesFollowCatalog(store: ClusterStore) {
  const activation = useStore(store, (s) => s.activation)
  useEffect(() => {
    if (!activation) return
    const { panes, focused, update } = usePanes.getState()
    const pane = panes.find((p) => p.id === focused)
    if (!pane || pane.locked || !pane.cluster || pane.cluster === activation.id) return
    update(focused, { cluster: activation.id })
  }, [activation])
}

/**
 * usePanesReleaseDisconnected: after the user disconnects a cluster, every
 * pane showing it lets it go (its cluster, selection and compare set clear),
 * so the workspace offers the cluster picker instead of an empty pane.
 */
export function usePanesReleaseDisconnected(store: ClusterStore) {
  const disconnection = useStore(store, (s) => s.disconnection)
  useEffect(() => {
    if (!disconnection) return
    const { panes, update } = usePanes.getState()
    for (const p of panes) {
      if (p.cluster === disconnection.id) update(p.id, { cluster: '', selection: null, compareClusters: undefined })
      else if (p.compareClusters?.includes(disconnection.id)) {
        const rest = p.compareClusters.filter((c) => c !== disconnection.id)
        update(p.id, { compareClusters: rest.length > 1 ? rest : undefined })
      }
    }
  }, [disconnection])
}

/**
 * usePaneTypeGuard keeps a pane's resource type valid for its cluster: once
 * the cluster's discovery is known, a type it serves at another version
 * switches to that version, and a type it does not serve is cleared (the
 * pane then shows its placeholder) instead of failing in the table.
 */
export function usePaneTypeGuard(paneId: string) {
  const cluster = usePaneCluster(paneId)
  const usable = useClusterUsable(cluster)
  const discovery = useDiscovery(cluster, usable)
  const pane = usePane(paneId)
  const gvr = pane?.view === 'resources' ? (pane.gvr ?? null) : null
  const types = discovery?.loading ? null : (discovery?.types ?? null)
  useEffect(() => {
    if (!gvr || !types) return
    const served = servedGVR(types, gvr)
    if (!sameGVR(served, gvr)) usePanes.getState().update(paneId, { gvr: served })
  }, [paneId, gvr, types])
}
