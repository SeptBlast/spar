import { ChevronRight, Cloud, Pin, PinOff, Search } from 'lucide-react'
import { useMemo, useRef, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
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

/** One visible treeitem, in display order. */
type Item = { key: string; kind: 'source'; source: string } | { key: string; kind: 'cluster'; id: string; parent: string }

const srcKey = (source: string) => `s:${source}`
const clusterKey = (id: string) => `c:${id}`

/**
 * ClusterTree is the cluster catalog (spec §6.3): a hotbar of pinned
 * clusters, a search box, "Local kubeconfigs" grouped by kubeconfig source
 * and a disabled "Cloud accounts" group (Phase 2). Clicking a row connects,
 * makes the cluster live and focuses it; expanding it makes it live and
 * shows its navigation tree; collapsing does not disconnect.
 *
 * Keyboard (WAI-ARIA tree): one tab stop; ↑/↓ move, Home/End jump, →
 * expands (or enters a source), ← collapses (or goes to the parent), Enter
 * or Space activates a cluster or toggles a source, P pins/unpins.
 */
export function ClusterTree({ store, renderNav, className }: ClusterTreeProps) {
  const clusters = useStore(store, (s) => s.clusters)
  const loadError = useStore(store, (s) => s.loadError)
  const expanded = useStore(store, (s) => s.expanded)
  const focusedCluster = useStore(store, (s) => s.focusedCluster)
  const [query, setQuery] = useState('')
  const [collapsedSources, setCollapsedSources] = useState<ReadonlySet<string>>(new Set())
  const [active, setActive] = useState<string | null>(null)
  const itemRefs = useRef(new Map<string, HTMLLIElement>())
  const q = query.trim().toLowerCase()
  const groups = useMemo(() => groupBySource(clusters.filter((c) => matches(c, q))), [clusters, q])

  const items = useMemo(() => {
    const out: Item[] = []
    for (const g of groups) {
      out.push({ key: srcKey(g.source), kind: 'source', source: g.source })
      if (collapsedSources.has(g.source)) continue
      for (const c of g.clusters) out.push({ key: clusterKey(c.id), kind: 'cluster', id: c.id, parent: srcKey(g.source) })
    }
    return out
  }, [groups, collapsedSources])

  const keys = items.map((i) => i.key)
  const preferred = active ?? (focusedCluster ? clusterKey(focusedCluster) : null)
  const tabStop = preferred && keys.includes(preferred) ? preferred : (keys[0] ?? null)

  const toggleSource = (source: string, open?: boolean) =>
    setCollapsedSources((prev) => {
      const next = new Set(prev)
      const isOpen = !prev.has(source)
      if ((open ?? !isOpen) === isOpen) return prev
      if (isOpen) next.add(source)
      else next.delete(source)
      return next
    })

  const focusItem = (key: string | undefined) => {
    if (!key) return
    setActive(key)
    itemRefs.current.get(key)?.focus()
  }

  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    const el = e.target as HTMLElement
    // Only keys pressed on a treeitem itself; content such as the
    // navigation slot handles its own keys.
    if (el.getAttribute('role') !== 'treeitem') return
    const key = el.dataset.key
    const i = keys.indexOf(key ?? '')
    const item = items[i]
    if (!item) return
    const { activate, setExpanded, pin, unpin } = store.getState()
    let handled = true
    switch (e.key) {
      case 'ArrowDown':
        focusItem(keys[i + 1])
        break
      case 'ArrowUp':
        focusItem(keys[i - 1])
        break
      case 'Home':
        focusItem(keys[0])
        break
      case 'End':
        focusItem(keys.at(-1))
        break
      case 'ArrowRight':
        if (item.kind === 'source') {
          if (collapsedSources.has(item.source)) toggleSource(item.source, true)
          else if (items[i + 1]?.kind === 'cluster') focusItem(keys[i + 1])
        } else if (!expanded.includes(item.id)) setExpanded(item.id, true)
        break
      case 'ArrowLeft':
        if (item.kind === 'source') toggleSource(item.source, false)
        else if (expanded.includes(item.id)) setExpanded(item.id, false)
        else focusItem(item.parent)
        break
      case 'Enter':
      case ' ':
        if (item.kind === 'source') toggleSource(item.source)
        else void activate(item.id)
        break
      case 'p':
      case 'P':
        if (item.kind !== 'cluster' || e.metaKey || e.ctrlKey || e.altKey) {
          handled = false
          break
        }
        void (store.getState().hotbar.includes(item.id) ? unpin(item.id) : pin(item.id))
        break
      default:
        handled = false
    }
    if (handled) e.preventDefault()
  }

  const register = (key: string) => (el: HTMLLIElement | null) => {
    if (el) itemRefs.current.set(key, el)
    else itemRefs.current.delete(key)
  }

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
        <section aria-labelledby="catalog-local" className="pb-2">
          <GroupHeading id="catalog-local">Local kubeconfigs</GroupHeading>
          {groups.length > 0 && (
            <ul role="tree" aria-label="Local kubeconfigs" onKeyDown={onKeyDown}>
              {groups.map((g) => {
                const key = srcKey(g.source)
                const open = !collapsedSources.has(g.source)
                return (
                  <SourceItem
                    key={g.source}
                    group={g}
                    open={open}
                    tabIndex={tabStop === key ? 0 : -1}
                    itemRef={register(key)}
                    onFocus={() => setActive(key)}
                    onToggle={() => toggleSource(g.source)}
                  >
                    {g.clusters.map((c) => {
                      const ck = clusterKey(c.id)
                      return (
                        <ClusterItem
                          key={c.id}
                          info={c}
                          store={store}
                          renderNav={renderNav}
                          tabIndex={tabStop === ck ? 0 : -1}
                          itemRef={register(ck)}
                          onFocus={() => setActive(ck)}
                        />
                      )
                    })}
                  </SourceItem>
                )
              })}
            </ul>
          )}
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

function GroupHeading({ children, id }: { children: ReactNode; id?: string }) {
  return (
    <div id={id} className="px-3 pt-2 pb-1 text-[10px] font-semibold tracking-wide text-muted-foreground uppercase">
      {children}
    </div>
  )
}

const ITEM_FOCUS = 'outline-none focus-visible:ring-2 focus-visible:ring-ring/60 focus-visible:ring-inset'

function SourceItem({
  group,
  open,
  tabIndex,
  itemRef,
  onFocus,
  onToggle,
  children,
}: {
  group: SourceGroup
  open: boolean
  tabIndex: number
  itemRef: (el: HTMLLIElement | null) => void
  onFocus: () => void
  onToggle: () => void
  children: ReactNode
}) {
  const label = sourceLabel(group.source)
  return (
    <li
      ref={itemRef}
      role="treeitem"
      aria-level={1}
      aria-expanded={open}
      aria-label={label}
      aria-selected={false}
      data-key={srcKey(group.source)}
      tabIndex={tabIndex}
      onFocus={(e) => e.target === e.currentTarget && onFocus()}
      className={ITEM_FOCUS}
    >
      <div
        onClick={onToggle}
        className="flex cursor-default items-center gap-1 px-2 py-0.5 text-[11px] text-muted-foreground hover:text-foreground"
      >
        <ChevronRight aria-hidden className={cn('size-3 transition-transform', open && 'rotate-90')} />
        <span title={group.source} className="truncate font-medium">
          {label}
        </span>
        <span aria-hidden className="ml-auto tabular-nums">
          {group.clusters.length}
        </span>
      </div>
      {open && (
        <ul role="group" aria-label={label}>
          {children}
        </ul>
      )}
    </li>
  )
}

const stop = (e: MouseEvent) => e.stopPropagation()

function ClusterItem({
  info,
  store,
  renderNav,
  tabIndex,
  itemRef,
  onFocus,
}: {
  info: ClusterInfo
  store: ClusterStore
  renderNav?: (id: string) => ReactNode
  tabIndex: number
  itemRef: (el: HTMLLIElement | null) => void
  onFocus: () => void
}) {
  const { id, name, state, tags } = info
  const live = useStore(store, (s) => s.liveClusters.includes(id))
  const focused = useStore(store, (s) => s.focusedCluster === id)
  const expanded = useStore(store, (s) => s.expanded.includes(id))
  const pinned = useStore(store, (s) => s.hotbar.includes(id))
  const error = useStore(store, (s) => s.connectErrors[id]?.message)
  const { activate, setExpanded, pin, unpin } = store.getState()

  const status = [STATE_LABEL[state], tags.production && 'production', tags.readOnly && 'read-only', pinned && 'pinned']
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
    <li
      ref={itemRef}
      role="treeitem"
      aria-level={2}
      aria-expanded={expanded}
      aria-selected={focused}
      aria-current={focused ? 'true' : undefined}
      aria-label={`${name} (${status})`}
      data-key={clusterKey(id)}
      data-testid={`cluster-${id}`}
      data-live={live ? 'true' : undefined}
      tabIndex={tabIndex}
      onFocus={(e) => e.target === e.currentTarget && onFocus()}
      onClick={() => void activate(id)}
      className={ITEM_FOCUS}
    >
      <div
        className={cn(
          'group flex cursor-default items-center gap-0.5 pr-2 pl-3 text-xs',
          focused ? 'bg-sidebar-accent font-medium text-foreground' : 'text-sidebar-foreground',
          !focused && live && 'bg-sidebar-accent/50',
        )}
      >
        <button
          type="button"
          tabIndex={-1}
          aria-label={`${expanded ? 'Collapse' : 'Expand'} ${name}`}
          aria-expanded={expanded}
          onClick={(e) => {
            stop(e)
            setExpanded(id, !expanded)
          }}
          className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-accent"
        >
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', expanded && 'rotate-90')} />
        </button>
        <span className="flex min-w-0 flex-1 items-center gap-1.5 py-1 pr-1">
          <span title={details} className="shrink-0">
            <ClusterAvatar info={info} withTestIds />
          </span>
          <span title={name} className="min-w-0 flex-1 truncate">
            {middleTruncate(name)}
          </span>
          <ProviderGlyph provider={info.provider} data-testid={`provider-${id}`} className="text-muted-foreground" />
        </span>
        <button
          type="button"
          tabIndex={-1}
          aria-label={pinned ? `Unpin ${name} from hotbar` : `Pin ${name} to hotbar`}
          aria-pressed={pinned}
          title={pinned ? 'Unpin from hotbar (P)' : 'Pin to hotbar (P)'}
          onClick={(e) => {
            stop(e)
            void (pinned ? unpin(id) : pin(id))
          }}
          className={cn(
            'flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-accent',
            !pinned && 'opacity-0 group-hover:opacity-100',
          )}
        >
          {pinned ? <PinOff aria-hidden className="size-3" /> : <Pin aria-hidden className="size-3" />}
        </button>
        <HealthDot info={info} testId={`health-dot-${id}`} className="ml-0.5" />
      </div>
      {expanded && (
        <div
          role="group"
          aria-label={`${name} navigation`}
          data-testid={`cluster-nav-${id}`}
          onClick={stop}
          className="py-0.5 pl-10"
        >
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
