import { useMemo } from 'react'
import { usePaneCluster, useSubscription } from '@/features/resources/useSubscription'
import type { Query } from '@/transport/types'

const NODES_GVR = { group: '', version: 'v1', resource: 'nodes' } as const

/**
 * ClusterOverview is the cluster's Overview entry (spec §6.4, §6.1). This is
 * the Phase 1 placeholder: the node count from a live nodes subscription,
 * held only while the view is open. Task 25 extends it with resource totals
 * and the GPU inventory.
 */
export function ClusterOverview({ paneId }: { paneId: string }) {
  const cluster = usePaneCluster(paneId)
  const q = useMemo<Query | null>(
    () =>
      cluster ? { clusters: [cluster], gvr: { ...NODES_GVR }, namespaces: [], labelSelector: '', search: '' } : null,
    [cluster],
  )
  const { state, error, loading } = useSubscription(q)

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-4">
      <h2 className="text-base font-semibold">Overview</h2>
      <dl className="grid w-fit grid-cols-[auto_auto] gap-x-6 gap-y-1 text-sm">
        <dt className="text-muted-foreground">Nodes</dt>
        <dd data-testid="overview-node-count" className="tabular-nums">
          {error ? <span className="text-status-error">{error.message}</span> : loading ? '…' : state.byKey.size}
        </dd>
      </dl>
      <p className="text-xs text-muted-foreground">GPU inventory arrives with Task 25.</p>
    </div>
  )
}
