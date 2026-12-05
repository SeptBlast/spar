import { memo, useCallback, useDeferredValue, useMemo, useState } from 'react'
import { usePaneCluster, useSubscription } from '@/features/resources/useSubscription'
import { usePanes } from '@/state/panes'
import type { Query } from '@/transport/types'
import { AppGroupCard } from './AppGroupCard'
import { createGrouper, workloadsOf, type AppResource, type Workload } from './applications'

const Group = memo(AppGroupCard)

function useWorkloads(cluster: string | null, resource: AppResource) {
  const q = useMemo<Query | null>(
    () =>
      cluster
        ? {
            clusters: [cluster],
            gvr: { group: 'apps', version: 'v1', resource },
            namespaces: [],
            labelSelector: '',
            search: '',
          }
        : null,
    [cluster, resource],
  )
  return useSubscription(q)
}

/**
 * ApplicationsView (spec §6.4) groups the Deployments, StatefulSets and
 * DaemonSets of the pane's cluster by application label and rolls their
 * health up. It subscribes only while it is mounted (the Applications view
 * is open); useSubscription unsubscribes on leave and never subscribes to
 * a cluster that is not usable. A kind the cluster does not serve is
 * reported and skipped.
 *
 * Updates are incremental: grouping runs on a deferred copy of the rows
 * (urgent input stays responsive under delta bursts), reuses unchanged
 * groups from the previous pass, and each group is a memoised component.
 */
export function ApplicationsView({ paneId }: { paneId: string }) {
  const cluster = usePaneCluster(paneId)
  const update = usePanes((s) => s.update)
  const d = useWorkloads(cluster, 'deployments')
  const st = useWorkloads(cluster, 'statefulsets')
  const ds = useWorkloads(cluster, 'daemonsets')
  const subs = [d, st, ds]

  const input = useMemo(
    () => [
      ...workloadsOf('deployments', d.state, d.error),
      ...workloadsOf('statefulsets', st.state, st.error),
      ...workloadsOf('daemonsets', ds.state, ds.error),
    ],
    [d.state, d.error, st.state, st.error, ds.state, ds.error],
  )
  const deferred = useDeferredValue(input)
  // Reuses the previous pass's groups, so unchanged groups keep their identity.
  const [grouper] = useState(createGrouper)
  const groups = useMemo(() => grouper(deferred), [grouper, deferred])

  // The deferred grouping lags the rows briefly; never call that "empty".
  const loading = subs.some((s) => s.loading) || deferred !== input
  const errors = subs.flatMap((s) => (s.error ? [s.error.message] : []))

  const open = useCallback(
    (wl: Workload) => {
      if (!cluster) return
      update(paneId, {
        cluster,
        view: 'resources',
        gvr: wl.gvr,
        selection: { cluster, gvr: wl.gvr, namespace: wl.row.namespace, name: wl.row.name },
      })
    },
    [cluster, paneId, update],
  )

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
      <div className="flex h-9 shrink-0 items-center gap-2 border-b px-3 text-xs">
        <span className="font-semibold">Applications</span>
        {loading && <span className="text-muted-foreground">Syncing workloads…</span>}
      </div>
      {errors.length > 0 && (
        <p role="note" className="border-b px-3 py-1.5 text-xs text-status-warn">
          Some workloads could not be listed: {errors.join('; ')}
        </p>
      )}
      {!loading && groups.length === 0 ? (
        <p className="p-6 text-center text-sm text-muted-foreground">
          No Deployments, StatefulSets or DaemonSets found.
        </p>
      ) : (
        <ul aria-label="Applications" className="flex flex-col gap-3 p-3">
          {groups.map((g) => (
            <Group key={g.key} group={g} onOpen={open} />
          ))}
        </ul>
      )}
    </div>
  )
}
