import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { withUsage } from '@/features/resources/usePodMetrics'
import type { ObjectRef, Usage } from '@/transport/types'
import { ResourcesCard } from '../ResourcesCard'
import { usePodResources } from '../usePodResources'

/** PodResourcesSection is the pod's total requests and limits, from the backend, and its current `usage`. */
export function PodResourcesSection({
  objRef,
  resourceVersion,
  usage,
}: {
  objRef: ObjectRef
  resourceVersion: string
  usage: Usage | undefined
}) {
  const usable = useClusterUsable(objRef.cluster)
  const { data, error } = usePodResources(objRef, resourceVersion)
  if (!usable) return <p className="text-muted-foreground">Not connected: totals show once the cluster is connected.</p>
  return (
    <>
      {error && <p className="text-status-error">Could not load resource totals: {error.message}</p>}
      {data ? (
        <ResourcesCard summary={withUsage(data, usage)} mode="pod" />
      ) : (
        !error && <p className="text-muted-foreground">Loading…</p>
      )}
    </>
  )
}
