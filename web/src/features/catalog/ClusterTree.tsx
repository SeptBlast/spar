import { ChevronRight, Cloud, Pin, PinOff, Search } from 'lucide-react'
import { useMemo, useState, type ReactNode } from 'react'
import { useStore } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { STATE_LABEL } from '@/features/clusters/health'
import { cn } from '@/lib/utils'
import type { ClusterInfo } from '@/transport/types'
import { ClusterAvatar, HealthDot } from './ClusterAvatar'
import { Hotbar } from './Hotbar'
import { middleTruncate, PROVIDER_LABEL, sourceLabel } from './names'
import { ProviderGlyph } from './providerGlyphs'

interface ClusterTreeProps {
  store: ClusterStore
  /**
   * Renders the navigation tree of an expanded cluster (spec §6.4, Task 29).
   * Without it the slot shows a placeholder.
   */
  renderNav?: (clusterId: string) => ReactNode
  className?: string
}

interface SourceGroup {
  source: string
  clusters: ClusterInfo[]
}

/** groupBySource keeps source order (the order ListClusters reports). */
function groupBySource(clusters: ClusterInfo[]): SourceGroup[] {
  const groups = new Map<string, SourceGroup>()
  for (const c of clusters) {
    const source = c.source || c.file
    let g = groups.get(source)
    if (!g) {
      g = { source, clusters: [] }
      groups.set(source, g)
    }
    g.clusters.push(c)
  }
  return [...groups.values()]
}

function matches(c: ClusterInfo, q: string): boolean {
  if (!q) return true
  return (
    c.name.toLowerCase().includes(q) ||
    c.provider.includes(q) ||
    PROVIDER_LABEL[c.provider].toLowerCase().includes(q)
  )
}

/**
 * ClusterTree is the cluster catalog (spec §6.3): a hotbar of pinned
 * clusters, a search box, "Local kubeconfigs" grouped by kubeconfig source
 * and a disabled "Cloud accounts" group (Phase 2). Clicking a row connects,
 * makes the cluster live and focuses it; expanding it makes it live and
 * shows its navigation tree; collapsing does not disconnect.
 */
export function ClusterTree({ store, renderNav, className }: ClusterTreeProps) {
  const clusters = useStore(store, (s) => s.clusters)
  const loadError = useStore(store, (s) => s.loadError)
  const [query, setQuery] = useState('')
  const q = query.trim().toLowerCase()
  const groups = useMemo(() => groupBySource(clusters.filter((c) => matches(c, q))), [clusters, q])

  return (
    <nav aria-label="Clusters" className={cn('flex h-full w-64 shrink-0 flex-col border-r bg-rail', className)}>
      <Hotbar store={store} />
      <div className="relative px-2 py-1.5">
        <Search aria-hidden className="pointer-events-none absolute top-1/2 left-4 size-3.5 -translate-y-1/2 text-muted-foreground" />
        <input
          type="search"
          aria-label="Filter clusters"
          placeholder="Filter by name or provider"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          className={cn(
            'h-7 w-full rounded-md border border-input bg-transparent pr-2 pl-7 text-xs outline-none',
            'placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/50',
          )}
        />
      </div>
      {/* Plain overflow: Radix ScrollArea lays its content out as a table,
          which defeats truncation of long names. */}
      <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto">
        <section role="group" aria-label="Local kubeconfigs" className="pb-2">
          <GroupHeading>Local kubeconfigs</GroupHeading>
          {groups.map((g) => (
            <SourceSection key={g.source} group={g} store={store} renderNav={renderNav} />
          ))}
          {loadError && (
            <p role="alert" className="px-3 py-1 text-[11px] text-destructive">
              {loadError.message}
            </p>
          )}
          {!loadError && groups.length === 0 && (
            <p className="px-3 py-1 text-[11px] text-muted-foreground">
              {q ? 'No clusters match.' : 'No kubeconfig contexts found.'}
            </p>
          )}
        </section>
        <section role="group" aria-label="Cloud accounts (Phase 2)" className="pb-2">
          <GroupHeading>
            Cloud accounts <span className="font-normal normal-case opacity-80">(Phase 2)</span>
          </GroupHeading>
          <span title="Cloud account discovery arrives in Phase 2" className="block px-2">
            <button
              type="button"
              disabled
              className="flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-xs text-muted-foreground disabled:cursor-not-allowed"
            >
              <Cloud aria-hidden className="size-3.5" />
              Connect cloud account…
            </button>
          </span>
        </section>
      </div>
    </nav>
  )
}

function GroupHeading({ children }: { children: ReactNode }) {
  return (
    <div className="px-3 pt-2 pb-1 text-[10px] font-semibold tracking-wide text-muted-foreground uppercase">
      {children}
    </div>
  )
}

function SourceSection({
  group,
  store,
  renderNav,
}: {
  group: SourceGroup
  store: ClusterStore
  renderNav?: (id: string) => ReactNode
}) {
  const label = sourceLabel(group.source)
  return (
    <div role="group" aria-label={label}>
      <div className="flex items-center gap-1 px-3 py-0.5 text-[11px] text-muted-foreground">
        <span title={group.source} className="truncate font-medium">
          {label}
        </span>
        <span aria-hidden className="ml-auto tabular-nums">
          {group.clusters.length}
        </span>
      </div>
      <ul>
        {group.clusters.map((c) => (
          <ClusterRow key={c.id} info={c} store={store} renderNav={renderNav} />
        ))}
      </ul>
    </div>
  )
}

function ClusterRow({
  info,
  store,
  renderNav,
}: {
  info: ClusterInfo
  store: ClusterStore
  renderNav?: (id: string) => ReactNode
}) {
  const { id, name, state, tags } = info
  const live = useStore(store, (s) => s.liveClusters.includes(id))
  const focused = useStore(store, (s) => s.focusedCluster === id)
  const expanded = useStore(store, (s) => s.expanded.includes(id))
  const pinned = useStore(store, (s) => s.hotbar.includes(id))
  const error = useStore(store, (s) => s.connectErrors[id]?.message)
  const { activate, setExpanded, pin, unpin } = store.getState()

  const status = [
    STATE_LABEL[state],
    tags.production && 'production',
    tags.readOnly && 'read-only',
  ]
    .filter(Boolean)
    .join(', ')
  const details = [
    `${STATE_LABEL[state]}${tags.production ? ' · production' : ''}${tags.readOnly ? ' · read-only' : ''}`,
    info.server,
    info.message,
    error && `Connect failed: ${error}`,
  ]
    .filter(Boolean)
    .join('\n')

  return (
    <li>
      <div
        className={cn(
          'group flex items-center gap-0.5 pr-2 pl-1',
          focused ? 'bg-sidebar-accent' : live && 'bg-sidebar-accent/50',
        )}
      >
        <button
          type="button"
          aria-label={`${expanded ? 'Collapse' : 'Expand'} ${name}`}
          aria-expanded={expanded}
          onClick={() => setExpanded(id, !expanded)}
          className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-accent"
        >
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', expanded && 'rotate-90')} />
        </button>
        <button
          type="button"
          data-testid={`cluster-${id}`}
          aria-label={`${name} (${status})`}
          aria-current={focused ? 'true' : undefined}
          data-live={live ? 'true' : undefined}
          onClick={() => void activate(id)}
          className={cn(
            'flex min-w-0 flex-1 items-center gap-1.5 rounded-md py-1 pr-1 text-left text-xs',
            'focus-visible:outline-2 focus-visible:outline-offset-1',
            focused ? 'font-medium text-foreground' : 'text-sidebar-foreground',
          )}
        >
          <span title={details} className="shrink-0">
            <ClusterAvatar info={info} withTestIds />
          </span>
          <span title={name} className="min-w-0 flex-1 truncate">
            {middleTruncate(name)}
          </span>
          <ProviderGlyph
            provider={info.provider}
            data-testid={`provider-${id}`}
            className="text-muted-foreground"
          />
        </button>
        <button
          type="button"
          aria-label={pinned ? `Unpin ${name} from hotbar` : `Pin ${name} to hotbar`}
          aria-pressed={pinned}
          onClick={() => void (pinned ? unpin(id) : pin(id))}
          className={cn(
            'flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-accent',
            !pinned && 'opacity-0 group-hover:opacity-100 focus-visible:opacity-100',
          )}
        >
          {pinned ? <PinOff aria-hidden className="size-3" /> : <Pin aria-hidden className="size-3" />}
        </button>
        <HealthDot info={info} testId={`health-dot-${id}`} className="ml-0.5" />
      </div>
      {expanded && (
        <div role="group" aria-label={`${name} navigation`} data-testid={`cluster-nav-${id}`} className="py-0.5 pl-8">
          {renderNav ? (
            renderNav(id)
          ) : (
            <p className="py-1 pr-2 text-[11px] text-muted-foreground">
              {live ? 'Browse resources in the Resources sidebar.' : 'Connecting…'}
            </p>
          )}
        </div>
      )}
    </li>
  )
}
