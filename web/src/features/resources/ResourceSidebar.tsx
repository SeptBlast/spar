import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { ScrollArea } from '@/components/ui/scroll-area'
import { cn } from '@/lib/utils'
import { usePane, usePanes } from '@/state/panes'
import { toSparError, type SparError } from '@/transport/transport'
import type { ResourceType } from '@/transport/types'
import { groupByCategory, sameGVR } from './resourceTypes'
import { usePaneCluster } from './useSubscription'

/** typeLabel disambiguates kinds served by several groups. */
function typeLabel(t: ResourceType, dupes: Set<string>): string {
  return dupes.has(t.kind) && t.gvr.group ? `${t.kind} (${t.gvr.group})` : t.kind
}

/**
 * The resource sidebar of a pane: resource types of the pane's cluster from
 * ListResourceTypes, grouped by category. Clicking a type shows it in the pane.
 */
export function ResourceSidebar({ paneId }: { paneId: string }) {
  const transport = useTransport()
  const cluster = usePaneCluster(paneId)
  const state = useStore(useClusterStore(), (s) => s.clusters.find((c) => c.id === cluster)?.state)
  const ready = state === 'ready' || state === 'degraded'
  const pane = usePane(paneId)
  const update = usePanes((s) => s.update)
  const [result, setResult] = useState<{ cluster: string; types: ResourceType[]; error: SparError | null } | null>(null)

  useEffect(() => {
    if (!cluster || !ready) return
    let cancelled = false
    transport.call('ListResourceTypes', cluster).then(
      (types) => !cancelled && setResult({ cluster, types: types ?? [], error: null }),
      (e: unknown) => !cancelled && setResult({ cluster, types: [], error: toSparError(e) }),
    )
    return () => {
      cancelled = true
    }
  }, [transport, cluster, ready])

  const current = result && result.cluster === cluster ? result : null
  const groups = current ? groupByCategory(current.types) : []
  const kinds = new Map<string, number>()
  for (const t of current?.types ?? []) kinds.set(t.kind, (kinds.get(t.kind) ?? 0) + 1)
  const dupes = new Set([...kinds].filter(([, n]) => n > 1).map(([k]) => k))

  return (
    <>
      <div className="flex h-9 shrink-0 items-center border-b px-3 text-xs font-semibold tracking-wide text-muted-foreground uppercase">
        Resources
      </div>
      {!cluster ? (
        <p className="p-3 text-xs text-muted-foreground">Resource types appear here once a cluster is connected.</p>
      ) : current?.error ? (
        <p className="p-3 text-xs text-status-error">Could not load resource types: {current.error.message}</p>
      ) : !current ? (
        <p className="p-3 text-xs text-muted-foreground">{ready ? 'Loading resource types…' : 'Waiting for the cluster…'}</p>
      ) : (
        <ScrollArea className="min-h-0 flex-1">
          <nav aria-label="Resource types" className="flex flex-col gap-3 py-2">
            {groups.map((g) => (
              <section key={g.category} aria-label={g.category}>
                <h3 className="px-3 pb-1 text-[11px] font-semibold tracking-wide text-muted-foreground uppercase">
                  {g.category}
                </h3>
                <ul>
                  {g.types.map((t) => {
                    const active = sameGVR(pane?.gvr, t.gvr)
                    return (
                      <li key={`${t.gvr.group}/${t.gvr.version}/${t.gvr.resource}`}>
                        <button
                          type="button"
                          aria-current={active ? 'page' : undefined}
                          title={`${t.gvr.resource}${t.gvr.group ? '.' + t.gvr.group : ''}/${t.gvr.version}`}
                          className={cn(
                            'w-full truncate px-3 py-1 text-left text-sm hover:bg-sidebar-accent hover:text-sidebar-accent-foreground',
                            active && 'bg-sidebar-accent font-medium text-sidebar-accent-foreground',
                          )}
                          onClick={() => update(paneId, { gvr: t.gvr, selection: null })}
                        >
                          {typeLabel(t, dupes)}
                        </button>
                      </li>
                    )
                  })}
                </ul>
              </section>
            ))}
          </nav>
        </ScrollArea>
      )}
    </>
  )
}
