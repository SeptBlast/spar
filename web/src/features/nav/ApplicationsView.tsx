import { useMemo } from 'react'
import { usePaneCluster, useSubscription } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import { usePanes } from '@/state/panes'
import type { Query } from '@/transport/types'
import { groupApplications, OTHER_APP, workloadsOf, type AppResource, type Workload } from './applications'

const HEALTH_DOT: Record<string, string> = {
  ok: 'bg-status-ok',
  warn: 'bg-status-warn',
  error: 'bg-status-error',
  pending: 'bg-status-pending',
}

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
 */
export function ApplicationsView({ paneId }: { paneId: string }) {
  const cluster = usePaneCluster(paneId)
  const update = usePanes((s) => s.update)
  const d = useWorkloads(cluster, 'deployments')
  const st = useWorkloads(cluster, 'statefulsets')
  const ds = useWorkloads(cluster, 'daemonsets')
  const subs = [d, st, ds]

  // A kind that failed to list (e.g. not served) is skipped and reported.
  const groups = useMemo(
    () =>
      groupApplications([
        ...workloadsOf('deployments', d.state, d.error),
        ...workloadsOf('statefulsets', st.state, st.error),
        ...workloadsOf('daemonsets', ds.state, ds.error),
      ]),
    [d.state, d.error, st.state, st.error, ds.state, ds.error],
  )

  const loading = subs.some((s) => s.loading)
  const errors = subs.flatMap((s) => (s.error ? [s.error.message] : []))

  const open = (wl: Workload) => {
    if (!cluster) return
    update(paneId, {
      cluster,
      view: 'resources',
      gvr: wl.gvr,
      selection: {
        cluster,
        gvr: wl.gvr,
        namespace: wl.row.namespace,
        name: wl.row.name,
      },
    })
  }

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
            <li
              key={g.name}
              aria-label={`${g.name} application, ${g.health}`}
              data-health={g.health}
              className="rounded-md border"
            >
              <div className="flex items-center gap-2 border-b px-3 py-1.5">
                <span aria-hidden className={cn('size-2 rounded-full', HEALTH_DOT[g.health])} />
                <h3 className={cn('text-sm font-medium', g.name === OTHER_APP && 'text-muted-foreground')}>{g.name}</h3>
                <span className="ml-auto text-xs text-muted-foreground tabular-nums">{g.workloads.length}</span>
              </div>
              <ul>
                {g.workloads.map((wl) => (
                  <li key={wl.row.key}>
                    <button
                      type="button"
                      onClick={() => open(wl)}
                      className="flex w-full items-center gap-2 px-3 py-1 text-left text-xs hover:bg-accent"
                    >
                      <span
                        aria-hidden
                        className={cn('size-1.5 shrink-0 rounded-full', HEALTH_DOT[wl.row.status] ?? 'bg-status-idle')}
                      />
                      <span className="truncate">{wl.row.name}</span>
                      <span className="ml-auto shrink-0 text-muted-foreground">
                        {wl.kind} · {wl.row.namespace}
                      </span>
                    </button>
                  </li>
                ))}
              </ul>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
