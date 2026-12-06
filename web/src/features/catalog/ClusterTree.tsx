import { ChevronRight, Cloud, LoaderCircle, Pin, PinOff, RefreshCw, RotateCw, Search, Unplug } from 'lucide-react'
import { useEffect, useMemo, useState, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import { useStore } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { STATE_LABEL } from '@/features/clusters/health'
import { gpuTooltip, syncSummaryCache, useSummaryCache } from '@/features/overview/summaryCache'
import { cn } from '@/lib/utils'
import { isMac } from './keyboard'
import type { ClusterInfo } from '@/transport/types'
import { ClusterAvatar, HealthDot } from './ClusterAvatar'
import { ClusterMenu } from './ClusterMenu'
import { Hotbar } from './Hotbar'
import { friendlyName, middleTruncate, PROVIDER_LABEL, sourceLabel } from './names'
import { ProviderGlyph } from './providerGlyphs'
import { firstChildTreeItem, TreeFocusContext, type TreeFocus } from './treeContext'

interface ClusterTreeProps {
  store: ClusterStore
  /**
   * Renders the navigation tree of an expanded cluster (spec §6.4): <li>
   * treeitems for the cluster's role=group, joined to this tree through
   * TreeFocusContext. Without it the slot shows a placeholder.
   */
  renderNav?: (clusterId: string) => ReactNode
  /**
   * Reloads an expanded cluster's navigation (discovery), e.g. after new
   * CRDs. Shown as a Refresh button on a live, expanded cluster; R does the
   * same from the keyboard.
   */
  onRefreshNav?: (clusterId: string) => void
  /** Opens Settings on the Kubeconfig files tab (row menu "Edit kubeconfig…"). */
  onOpenSettings?: (file?: string) => void
  className?: string
}

interface SourceGroup {
  source: string
  clusters: ClusterInfo[]
}

/** The pseudo source holding live clusters, listed first. */
const CONNECTED = '\u0000connected'

/**
 * groupBySource keeps source order (the order ListClusters reports). Live
 * clusters go to a "Connected" group first instead of their source, so
 * each cluster appears once.
 */
function groupBySource(clusters: ClusterInfo[], live: ReadonlySet<string>): SourceGroup[] {
  const groups = new Map<string, SourceGroup>()
  const connected = clusters.filter((c) => live.has(c.id))
  if (connected.length) groups.set(CONNECTED, { source: CONNECTED, clusters: connected })
  for (const c of clusters) {
    if (live.has(c.id)) continue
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
    c.name.toLowerCase().includes(q) || c.provider.includes(q) || PROVIDER_LABEL[c.provider].toLowerCase().includes(q)
  )
}

/** One visible treeitem, in display order. */
type Item =
  { key: string; kind: 'source'; source: string } | { key: string; kind: 'cluster'; id: string; parent: string }

const srcKey = (source: string) => `s:${source}`
const clusterKey = (id: string) => `c:${id}`
/** Keys of items nested in a cluster's navigation (not sources or clusters). */
const isNestedKey = (key: string) => !key.startsWith('s:') && !key.startsWith('c:')

/**
 * ClusterTree is the cluster catalog (spec §6.3): a hotbar of pinned
 * clusters, a search box, "Local kubeconfigs" grouped by kubeconfig source
 * and a disabled "Cloud accounts" group (Phase 2). Clicking a row connects,
 * makes the cluster live and focuses it; expanding it makes it live and
 * shows its navigation tree; collapsing does not disconnect.
 *
 * Keyboard (WAI-ARIA tree): one tab stop; ↑/↓ move, Home/End jump, →
 * expands (or enters a source or an expanded cluster's navigation), ←
 * collapses (or goes to the parent), Enter or Space activates a cluster or
 * toggles a source, P pins/unpins, R refreshes an expanded cluster's
 * navigation. ↑/↓/Home/End walk every visible
 * treeitem in document order, so the nested navigation tree is seamless;
 * its own →/←/Enter are handled by its items.
 */
export function ClusterTree({ store, renderNav, onRefreshNav, onOpenSettings, className }: ClusterTreeProps) {
  const clusters = useStore(store, (s) => s.clusters)
  const loadError = useStore(store, (s) => s.loadError)
  const expanded = useStore(store, (s) => s.expanded)
  const focusedCluster = useStore(store, (s) => s.focusedCluster)
  // Cached GPU summaries for tooltips never outlive a cluster's session.
  useEffect(() => syncSummaryCache(store), [store])
  const liveIds = useStore(store, (s) => s.liveClusters)
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<'source' | 'name'>('source')
  const [hideUnreachable, setHideUnreachable] = useState(false)
  const [collapsedSources, setCollapsedSources] = useState<ReadonlySet<string>>(new Set())
  const [active, setActive] = useState<string | null>(null)
  // Mutable registry of mounted treeitems, read only in handlers.
  const [itemEls] = useState(() => new Map<string, HTMLLIElement>())
  const q = query.trim().toLowerCase()
  const groups = useMemo(() => {
    const live = new Set(liveIds)
    let shown = clusters.filter(
      (c) => matches(c, q) && !(hideUnreachable && c.state === 'unreachable' && !live.has(c.id)),
    )
    if (sort === 'name') shown = [...shown].sort((a, b) => friendlyName(a).title.localeCompare(friendlyName(b).title))
    return groupBySource(shown, live)
  }, [clusters, q, liveIds, sort, hideUnreachable])

  const items = useMemo(() => {
    const out: Item[] = []
    for (const g of groups) {
      out.push({ key: srcKey(g.source), kind: 'source', source: g.source })
      if (collapsedSources.has(g.source)) continue
      for (const c of g.clusters)
        out.push({ key: clusterKey(c.id), kind: 'cluster', id: c.id, parent: srcKey(g.source) })
    }
    return out
  }, [groups, collapsedSources])

  const keys = items.map((i) => i.key)
  const preferred = active ?? (focusedCluster ? clusterKey(focusedCluster) : null)
  // A nested (navigation) item is not in `keys`; it holds the tab stop only
  // while mounted, because unmounting clears `active` (see register).
  const tabStop = preferred && (keys.includes(preferred) || isNestedKey(preferred)) ? preferred : (keys[0] ?? null)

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
    itemEls.get(key)?.focus()
  }

  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    const el = e.target as HTMLElement
    // Only keys pressed on a treeitem itself.
    if (el.getAttribute('role') !== 'treeitem') return
    // Every visible treeitem, nested navigation included, in display order.
    const visible = [...e.currentTarget.querySelectorAll<HTMLElement>('[role="treeitem"]')]
    const at = visible.indexOf(el)
    const move = (target: HTMLElement | undefined) => {
      if (!target) return
      if (target.dataset.key) setActive(target.dataset.key)
      target.focus()
    }
    switch (e.key) {
      case 'ArrowDown':
        move(visible[at + 1])
        e.preventDefault()
        return
      case 'ArrowUp':
        move(visible[at - 1])
        e.preventDefault()
        return
      case 'Home':
        move(visible[0])
        e.preventDefault()
        return
      case 'End':
        move(visible.at(-1))
        e.preventDefault()
        return
    }
    // The rest applies to sources and clusters; nested items handle their own.
    const i = keys.indexOf(el.dataset.key ?? '')
    const item = items[i]
    if (!item) return
    const { activate, setExpanded, pin, unpin } = store.getState()
    let handled = true
    switch (e.key) {
      case 'ArrowRight':
        if (item.kind === 'source') {
          if (collapsedSources.has(item.source)) toggleSource(item.source, true)
          else if (items[i + 1]?.kind === 'cluster') focusItem(keys[i + 1])
        } else if (!expanded.includes(item.id)) setExpanded(item.id, true)
        else move(firstChildTreeItem(el) ?? undefined)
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
      case 'r':
      case 'R':
        if (item.kind !== 'cluster' || !onRefreshNav || e.metaKey || e.ctrlKey || e.altKey) {
          handled = false
          break
        }
        onRefreshNav(item.id)
        break
      case 'p':
      case 'P':
        if (item.kind !== 'cluster' || e.metaKey || e.ctrlKey || e.altKey) {
          handled = false
          break
        }
        void (store.getState().hotbar.includes(item.id) ? unpin(item.id) : pin(item.id))
        break
      case 'd':
      case 'D':
        if (
          item.kind !== 'cluster' ||
          e.metaKey ||
          e.ctrlKey ||
          e.altKey ||
          !store.getState().liveClusters.includes(item.id)
        ) {
          handled = false
          break
        }
        void store.getState().disconnect(item.id)
        break
      default:
        handled = false
    }
    if (handled) e.preventDefault()
  }

  // One stable ref callback per key, so React calls it only on mount and
  // unmount. A nested item that held the tab stop and goes away (its
  // cluster collapsed) hands it back, so the tree keeps exactly one.
  const [refCallbacks] = useState(() => new Map<string, (el: HTMLLIElement | null) => void>())
  const register = (key: string) => {
    let cb = refCallbacks.get(key)
    if (!cb) {
      cb = (el) => {
        if (el) {
          itemEls.set(key, el)
          return
        }
        itemEls.delete(key)
        if (isNestedKey(key)) setActive((a) => (a === key ? null : a))
      }
      refCallbacks.set(key, cb)
    }
    return cb
  }

  const treeFocus: TreeFocus = { tabStop, setActive, register }

  return (
    <nav aria-label="Clusters" className={cn('flex h-full w-64 shrink-0 flex-col border-r bg-rail', className)}>
      <Hotbar store={store} />
      <div className="relative px-2 py-1.5">
        <Search
          aria-hidden
          className="pointer-events-none absolute top-1/2 left-4 size-3.5 -translate-y-1/2 text-muted-foreground"
        />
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
        <div className="mt-1 flex items-center gap-2 text-[11px] text-muted-foreground">
          <select
            aria-label="Sort clusters"
            title="Sort clusters"
            value={sort}
            onChange={(e) => setSort(e.target.value as 'source' | 'name')}
            className="rounded border border-input bg-transparent px-1 py-0.5"
          >
            <option value="source">Kubeconfig order</option>
            <option value="name">Name</option>
          </select>
          <label className="ml-auto inline-flex items-center gap-1" title="Hide clusters that could not be reached">
            <input type="checkbox" checked={hideUnreachable} onChange={(e) => setHideUnreachable(e.target.checked)} />
            Hide unreachable
          </label>
        </div>
      </div>
      {/* Plain overflow: Radix ScrollArea lays its content out as a table,
          which defeats truncation of long names. */}
      <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto">
        <section aria-labelledby="catalog-local" className="pb-2">
          <GroupHeading id="catalog-local">Local kubeconfigs</GroupHeading>
          {groups.length > 0 && (
            <TreeFocusContext value={treeFocus}>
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
                            onOpenSettings={onOpenSettings}
                            info={c}
                            store={store}
                            renderNav={renderNav}
                            onRefreshNav={onRefreshNav}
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
            </TreeFocusContext>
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
  const connected = group.source === CONNECTED
  const label = connected ? 'Connected' : sourceLabel(group.source)
  const ready = group.clusters.filter((c) => c.state === 'ready' || c.state === 'degraded').length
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
        <span
          title={connected ? 'Clusters connected now' : group.source}
          className={cn('truncate font-medium', connected && 'text-foreground')}
        >
          {label}
        </span>
        <span
          aria-hidden
          className="ml-auto tabular-nums"
          title={connected ? `${ready} ready of ${group.clusters.length}` : `${group.clusters.length} contexts`}
        >
          {connected ? `${ready}/${group.clusters.length}` : group.clusters.length}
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
  onRefreshNav,
  onOpenSettings,
  tabIndex,
  itemRef,
  onFocus,
}: {
  info: ClusterInfo
  store: ClusterStore
  onOpenSettings?: (file?: string) => void
  renderNav?: (id: string) => ReactNode
  onRefreshNav?: (id: string) => void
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
  // GPU totals per family from the last ClusterSummary; never fetched here.
  const gpus = useSummaryCache((s) => gpuTooltip(s.byCluster[id]))
  const { activate, setExpanded, pin, unpin } = store.getState()

  const friendly = friendlyName(info)
  const failed = live && (state === 'auth_expired' || state === 'unreachable')
  // Live states other than Ready get words under the name, not only a dot.
  const stateNote =
    state === 'connecting'
      ? { text: 'Connecting…', className: 'text-muted-foreground', spin: true }
      : state === 'auth_expired' || state === 'unreachable' || state === 'degraded'
        ? {
            text: STATE_LABEL[state],
            className: state === 'degraded' ? 'text-status-warn' : 'text-status-error',
            spin: false,
          }
        : error && !live
          ? { text: 'Connect failed', className: 'text-status-error', spin: false }
          : null
  const status = [STATE_LABEL[state], tags.production && 'production', tags.readOnly && 'read-only', pinned && 'pinned']
    .filter(Boolean)
    .join(', ')
  const details = [
    `${STATE_LABEL[state]}${tags.production ? ' · production' : ''}${tags.readOnly ? ' · read-only' : ''}`,
    info.server,
    info.message,
    error && `Connect failed: ${error}`,
    gpus,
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
      onClick={(e) => {
        // ⌘-click (Ctrl off macOS) toggles the live set without moving any pane.
        if (isMac ? e.metaKey : e.ctrlKey) {
          if (live) store.getState().dropLive(id)
          else void store.getState().connect(id, { focus: false })
          return
        }
        void activate(id)
      }}
      className={ITEM_FOCUS}
    >
      <ClusterMenu info={info} store={store} onOpenSettings={onOpenSettings}>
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
            <span className="grid min-w-0 flex-1 leading-tight">
              <span title={name} className="truncate">
                {friendly.title === name ? middleTruncate(name) : friendly.title}
              </span>
              {stateNote ? (
                <span
                  title={info.message || error || STATE_LABEL[state]}
                  className={cn('flex items-center gap-1 truncate text-[10px]', stateNote.className)}
                >
                  {stateNote.spin && <LoaderCircle aria-hidden className="size-2.5 shrink-0 animate-spin" />}
                  {stateNote.text}
                </span>
              ) : (
                friendly.subtitle && (
                  <span title={info.server} className="truncate text-[10px] text-muted-foreground">
                    {friendly.subtitle}
                  </span>
                )
              )}
            </span>
            <ProviderGlyph provider={info.provider} data-testid={`provider-${id}`} className="text-muted-foreground" />
          </span>
          {failed && (
            <button
              type="button"
              tabIndex={-1}
              aria-label={`Reconnect ${name}`}
              title="Reconnect"
              onClick={(e) => {
                stop(e)
                void store.getState().connect(id, { focus: false })
              }}
              className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
            >
              <RotateCw aria-hidden className="size-3" />
            </button>
          )}
          {onRefreshNav && expanded && live && (
            <button
              type="button"
              tabIndex={-1}
              aria-label={`Refresh ${name} resource types`}
              title="Refresh resource types (R)"
              onClick={(e) => {
                stop(e)
                onRefreshNav(id)
              }}
              className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground opacity-0 group-hover:opacity-100 hover:bg-accent"
            >
              <RefreshCw aria-hidden className="size-3" />
            </button>
          )}
          {live && (
            <button
              type="button"
              tabIndex={-1}
              aria-label={`Disconnect ${name}`}
              title="Disconnect (D)"
              onClick={(e) => {
                stop(e)
                void store.getState().disconnect(id)
              }}
              className="flex size-5 shrink-0 items-center justify-center rounded text-muted-foreground opacity-0 group-hover:opacity-100 hover:bg-accent hover:text-status-error"
            >
              <Unplug aria-hidden className="size-3" />
            </button>
          )}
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
      </ClusterMenu>
      {expanded && (
        <ul
          role="group"
          aria-label={`${name} navigation`}
          data-testid={`cluster-nav-${id}`}
          onClick={stop}
          className="py-0.5 pl-8"
        >
          {renderNav ? (
            renderNav(id)
          ) : (
            <li role="presentation" className="py-1 pr-2 text-[11px] text-muted-foreground">
              {live ? 'Navigation unavailable.' : 'Connecting…'}
            </li>
          )}
        </ul>
      )}
    </li>
  )
}
