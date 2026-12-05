import { useCallback } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePolledCall, type Polled } from '@/features/resources/usePolledCall'
import type { ObjectRef, ResourceSummary } from '@/transport/types'

/** How often a node's Resources card refreshes while visible. */
export const NODE_RESOURCES_POLL_MS = 30_000

export function isNodesRef(ref: ObjectRef): boolean {
  return ref.gvr.group === '' && ref.gvr.resource === 'nodes'
}

/**
 * useNodeResources polls NodeResources for a node while the cluster is
 * usable (it never connects), every 30s while the window is visible.
 */
export function useNodeResources(ref: ObjectRef, enabled: boolean): Polled<ResourceSummary> {
  const transport = useTransport()
  const usable = useClusterUsable(ref.cluster)
  const fetch = useCallback((key: string) => transport.call('NodeResources', JSON.parse(key) as ObjectRef), [transport])
  return usePolledCall(enabled && usable ? JSON.stringify(ref) : null, fetch, NODE_RESOURCES_POLL_MS)
}
