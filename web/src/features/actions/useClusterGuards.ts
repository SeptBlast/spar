import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'

/** Tooltip on every mutate control of a read-only cluster. */
export const READ_ONLY_TOOLTIP = 'Cluster is read-only'
/** Why "Shell" on a node is disabled on a cluster that has not enabled it. */
export const NODE_SHELL_DISABLED = 'Node shell is not enabled for this cluster (Settings → Clusters)'

export interface ClusterGuards {
  /** Every mutation (save, delete, reveal-for-edit) is disabled. */
  readOnly: boolean
  /** Deletes need typed confirmation; the app shell gets a red accent. */
  production: boolean
}

/**
 * useClusterGuards reads a cluster's tags (spec §6.4). An unknown cluster
 * has no guards; the backend enforces both tags again on every call.
 */
export function useClusterGuards(clusterId: string | null | undefined): ClusterGuards {
  const store = useClusterStore()
  const readOnly = useStore(store, (s) => !!s.clusters.find((c) => c.id === clusterId)?.tags.readOnly)
  const production = useStore(store, (s) => !!s.clusters.find((c) => c.id === clusterId)?.tags.production)
  return { readOnly, production }
}

/** useNodeShellEnabled reports whether a cluster allows privileged node shells. */
export function useNodeShellEnabled(clusterId: string | null | undefined): boolean {
  const store = useClusterStore()
  return useStore(store, (s) => !!s.clusters.find((c) => c.id === clusterId)?.tags.nodeShell)
}
