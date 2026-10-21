import { useCallback } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePolledCall, type Polled } from '@/features/resources/usePolledCall'
import type { ObjectRef, ResourceSummary } from '@/transport/types'


/**
 * usePodResources asks the backend for a pod's effective requests and
 * limits (core PodResources: the scheduler's rule plus overhead, the single
 * source of truth). No timer: totals change only with the pod, so it is
 * keyed on ref + resourceVersion, and null (no call, no
 * connect) while the cluster is not usable.
 */
export function usePodResources(ref: ObjectRef, resourceVersion: string): Polled<ResourceSummary> {
  const transport = useTransport()
  const usable = useClusterUsable(ref.cluster)
  const fetch = useCallback(
    (key: string) => transport.call('PodResources', (JSON.parse(key) as [ObjectRef, string])[0]),
    [transport],
  )
  return usePolledCall(usable ? JSON.stringify([ref, resourceVersion]) : null, fetch, 0)
}
