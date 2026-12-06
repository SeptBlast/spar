import { Search } from 'lucide-react'
import { useState } from 'react'
import { useStore } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { STATE_LABEL } from '@/features/clusters/health'
import { cn } from '@/lib/utils'
import { ClusterAvatar, HealthDot } from './ClusterAvatar'
import { useClusterListPrefs, visibleClusters } from './listPrefs'
import { friendlyName } from './names'
import { ProviderGlyph } from './providerGlyphs'

/**
 * ClusterPicker fills an empty workspace (no cluster selected): every
 * kubeconfig context as a card with its readable name, location, provider
 * and state, searchable and following the list preferences (sort, hide
 * unreachable). Clicking a card connects to it, like a catalog click.
 */
export function ClusterPicker({
  store,
  exclude,
}: {
  store: ClusterStore
  /** Leave this cluster out (shown elsewhere). */ exclude?: string
}) {
  const all = useStore(store, (s) => s.clusters)
  const clusters = exclude ? all.filter((c) => c.id !== exclude) : all
  const live = useStore(store, (s) => s.liveClusters)
  const sort = useClusterListPrefs((s) => s.sort)
  const hideUnreachable = useClusterListPrefs((s) => s.hideUnreachable)
  const [query, setQuery] = useState('')
  const shown = visibleClusters(clusters, { query, sort, hideUnreachable, live: new Set(live) })

  if (clusters.length === 0) {
    return (
      <p className="m-auto p-6 text-sm text-muted-foreground">
        No kubeconfig contexts found. Add a source in Settings (⌘,).
      </p>
    )
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-auto p-6">
      <div className="flex items-center gap-3">
        <h2 className="text-sm font-semibold">Clusters</h2>
        <span className="text-xs text-muted-foreground">
          {exclude ? 'Or pick another' : `${clusters.length} contexts · click one to connect`}
        </span>
        <div className="relative ml-auto w-64">
          <Search
            aria-hidden
            className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted-foreground"
          />
          <input
            type="search"
            aria-label="Search clusters"
            title="Search clusters by name or provider"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            className="h-7 w-full rounded-md border border-input bg-transparent pr-2 pl-7 text-xs outline-none focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/50"
          />
        </div>
      </div>
      {shown.length === 0 ? (
        <p className="text-xs text-muted-foreground">No clusters match.</p>
      ) : (
        <ul aria-label="Clusters" className="grid grid-cols-[repeat(auto-fill,minmax(15rem,1fr))] gap-2">
          {shown.map((c) => {
            const f = friendlyName(c)
            return (
              <li key={c.id}>
                <button
                  type="button"
                  title={`${c.name}${c.message ? `\n${c.message}` : ''}`}
                  aria-label={`Connect ${f.title}`}
                  onClick={() => void store.getState().activate(c.id)}
                  className={cn(
                    'flex w-full items-center gap-2 rounded-md border bg-background p-2 text-left text-xs hover:border-ring hover:bg-accent/40',
                    c.tags.production && 'border-l-2 border-l-production',
                  )}
                >
                  <ClusterAvatar info={c} />
                  <span className="grid min-w-0 flex-1 leading-tight">
                    <span className="truncate font-medium">{f.title}</span>
                    <span className="truncate text-[10px] text-muted-foreground">
                      {f.subtitle || STATE_LABEL[c.state]}
                    </span>
                  </span>
                  <ProviderGlyph provider={c.provider} className="text-muted-foreground" />
                  <HealthDot info={c} />
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </div>
  )
}
