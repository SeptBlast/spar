import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import type { ObjectRef } from '@/transport/types'
import { ResourcesCard } from '../ResourcesCard'
import { usePodResources } from '../usePodResources'

/** PodResourcesSection is the pod's total requests and limits, from the backend. */
export function PodResourcesSection({ objRef, resourceVersion }: { objRef: ObjectRef; resourceVersion: string }) {
  const usable = useClusterUsable(objRef.cluster)
  const { data, error } = usePodResources(objRef, resourceVersion)
  if (!usable) return <p className="text-muted-foreground">Not connected: totals show once the cluster is connected.</p>
  return (
    <>
      {error && <p className="text-status-error">Could not load resource totals: {error.message}</p>}
      {data ? <ResourcesCard summary={data} mode="pod" /> : !error && <p className="text-muted-foreground">Loading…</p>}
    </>
  )
}
