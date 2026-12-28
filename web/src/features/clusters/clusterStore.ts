import { createStore, type StoreApi } from 'zustand/vanilla'
import { toSparError, type SparError, type Transport } from '@/transport/transport'
import type { ClusterInfo, ClusterState } from '@/transport/types'

/**
 * Cluster catalog state (spec §6.2, §6.3). Several clusters can be live at once:
 * `liveClusters` is the live set, `focusedCluster` the one the workspace is
 * showing. Cluster state (`clusters[].state`) only changes from backend data
 * (ListClusters and cluster-state events), never optimistically.
 */
export interface ClusterStoreState {
  /** Catalog order: as ListClusters returned it, new contexts appended. */
  clusters: ClusterInfo[]
  /** Clusters the user has made live, in the order they were added. */
  liveClusters: string[]
  focusedCluster: string | null
  /** Last ConnectCluster error per cluster; cleared on the next attempt. */
  connectErrors: Record<string, SparError | undefined>
  /**
   * Clusters that dropped from a working connection to unreachable (and are
   * perhaps reconnecting): their open tables keep the cached data.
   */
  stale: Record<string, true | undefined>
  /** Counts recoveries from stale, so kept subscriptions subscribe again. */
  recoveries: Record<string, number | undefined>
  loadError: SparError | null
  loaded: boolean
  /**
   * Pinned cluster IDs in hotbar order (spec §6.3), as persisted. May name
   * clusters that no longer exist; the hotbar hides those but keeps them.
   */
  hotbar: string[]
  /** Last GetHotbar/SetHotbar error; cleared on the next successful save. */
  hotbarError: SparError | null
  /** Clusters expanded in the catalog tree. Collapsing does not disconnect. */
  expanded: string[]
  /**
   * The last explicit activation (a catalog or hotbar click, or a hotbar
   * chord), with a sequence number so repeats are distinct. Panes follow
   * these, never plain focus changes (background connects, sync).
   */
  activation: { id: string; seq: number } | null
  /** The last explicit disconnect; panes showing that cluster let it go. */
  disconnection: { id: string; seq: number } | null

  /**
   * Subscribe to cluster-state events, then load. Returns an unsubscribe.
   * A "disconnected" event drops the cluster from the live set and schedules
   * a debounced refresh that prunes contexts removed from kubeconfig.
   */
  start(): Promise<() => void>
  /** Reload from ListClusters. */
  refresh(): Promise<void>
  /** Plain click: connect, add to the live set and focus; records an activation. */
  activate(id: string): Promise<void>
  /**
   * Connect and add to the live set. `focus: false` keeps the current view;
   * Task 26 binds ⌘-click to it.
   */
  connect(id: string, opts?: { focus?: boolean }): Promise<void>
  /**
   * End the cluster's connection (DisconnectCluster): it leaves the live
   * set and collapses, its tables and informers stop, nothing reconnects
   * until the user connects again. Panes showing it let it go (disconnection).
   */
  disconnect(id: string): Promise<void>
  focus(id: string | null): void
  /** Expand or collapse a cluster in the tree; expanding makes it live. */
  setExpanded(id: string, open: boolean): void
  /** Replace the hotbar and persist it; rolls back if SetHotbar fails. */
  setHotbar(ids: string[]): Promise<void>
  pin(id: string): Promise<void>
  /** Persist a cluster's guard tags (SetClusterTags). */
  setTags(id: string, tags: ClusterInfo['tags']): Promise<void>
  unpin(id: string): Promise<void>
}

export type ClusterStore = StoreApi<ClusterStoreState>

/** States in which the backend holds a connection for the cluster. */
const CONNECTED_STATES: ReadonlySet<ClusterState> = new Set(['connecting', 'ready', 'degraded'])

export function isConnectedState(s: ClusterState): boolean {
  return CONNECTED_STATES.has(s)
}

/**
 * isUsable reports whether cluster-scoped calls may be made for `id`: the
 * user made it live and the backend reports a working connection (ready, or
 * degraded, which keeps its connection). Spar never contacts a cluster that
 * is not usable; the UI offers an explicit Connect instead.
 */
export function isUsable(s: Pick<ClusterStoreState, 'clusters' | 'liveClusters'>, id: string | null | undefined): boolean {
  if (!id || !s.liveClusters.includes(id)) return false
  const st = s.clusters.find((c) => c.id === id)?.state
  return st === 'ready' || st === 'degraded'
}

/**
 * isViewable reports whether what is already shown for `id` may stay: it is
 * usable, or live and stale. New calls need isUsable.
 */
export function isViewable(
  s: Pick<ClusterStoreState, 'clusters' | 'liveClusters' | 'stale'>,
  id: string | null | undefined,
): boolean {
  return isUsable(s, id) || (!!id && !!s.stale[id] && s.liveClusters.includes(id))
}

/** The stale and recovery bookkeeping for one cluster-state event. */
function staleness(s: ClusterStoreState, info: ClusterInfo): Pick<ClusterStoreState, 'stale' | 'recoveries'> {
  const prev = s.clusters.find((c) => c.id === info.id)?.state
  const was = !!s.stale[info.id]
  const is =
    info.state === 'unreachable'
      ? was || prev === 'ready' || prev === 'degraded'
      : info.state === 'connecting' && was
  const recovered = was && (info.state === 'ready' || info.state === 'degraded')
  return {
    stale: is === was ? s.stale : { ...s.stale, [info.id]: is || undefined },
    recoveries: recovered ? { ...s.recoveries, [info.id]: (s.recoveries[info.id] ?? 0) + 1 } : s.recoveries,
  }
}

function upsert(list: ClusterInfo[], info: ClusterInfo): ClusterInfo[] {
  const i = list.findIndex((c) => c.id === info.id)
  if (i < 0) return [...list, info]
  const next = list.slice()
  next[i] = info
  return next
}

/** Debounce for the reload that prunes contexts removed from kubeconfig. */
export const PRUNE_REFRESH_MS = 250

export function createClusterStore(transport: Transport): ClusterStore {
  return createStore<ClusterStoreState>()((set, get) => {
    // Clusters reported by events while a ListClusters call is in flight;
    // their state is newer than the list's.
    let seenFromEvents = new Map<string, ClusterInfo>()
    let inFlight = 0
    let pruneTimer: ReturnType<typeof setTimeout> | undefined

    // A context removed from kubeconfig ends with a "disconnected"
    // cluster-state and then disappears from ListClusters. Coalesce bursts of
    // such events into one reload that replaces the list.
    const schedulePrune = () => {
      clearTimeout(pruneTimer)
      pruneTimer = setTimeout(() => {
        pruneTimer = undefined
        void get().refresh()
      }, PRUNE_REFRESH_MS)
    }

    const loadHotbar = async () => {
      try {
        const ids = (await transport.call('GetHotbar')) ?? []
        set({ hotbar: ids, hotbarError: null })
      } catch (e) {
        set({ hotbarError: toSparError(e) })
      }
    }

    // Serialise hotbar saves so they reach the backend in order.
    let hotbarSave: Promise<void> = Promise.resolve()

    return {
      clusters: [],
      liveClusters: [],
      focusedCluster: null,
      connectErrors: {},
      stale: {},
      recoveries: {},
      loadError: null,
      loaded: false,
      hotbar: [],
      hotbarError: null,
      expanded: [],
      activation: null,
      disconnection: null,

      async start() {
        const off = transport.onEvent((ev) => {
          if (ev.type !== 'cluster-state' || !ev.cluster) return
          const info = ev.cluster
          if (!get().loaded || inFlight > 0) seenFromEvents.set(info.id, info)
          set((s) => {
            const clusters = upsert(s.clusters, info)
            const kept = staleness(s, info)
            if (info.state !== 'disconnected') return { clusters, ...kept }
            return {
              clusters,
              ...kept,
              liveClusters: s.liveClusters.filter((id) => id !== info.id),
              focusedCluster: s.focusedCluster === info.id ? null : s.focusedCluster,
            }
          })
          if (info.state === 'disconnected') schedulePrune()
        })
        await Promise.all([get().refresh(), loadHotbar()])
        return () => {
          off()
          clearTimeout(pruneTimer)
          pruneTimer = undefined
        }
      },

      async refresh() {
        inFlight++
        try {
          const list = (await transport.call('ListClusters')) ?? []
          const merged = list.map((c) => seenFromEvents.get(c.id) ?? c)
          // Keep contexts announced by events but not yet listed, unless
          // their last word was "disconnected" (i.e. removed).
          for (const c of seenFromEvents.values()) {
            if (c.state !== 'disconnected' && !merged.some((m) => m.id === c.id)) merged.push(c)
          }
          const ids = new Set(merged.map((c) => c.id))
          set((s) => {
            // Keep the user's live set; add clusters the backend already
            // holds connections for (e.g. after a webview reload).
            const live = s.liveClusters.filter((id) => ids.has(id))
            for (const c of merged) {
              if (isConnectedState(c.state) && !live.includes(c.id)) live.push(c.id)
            }
            const focused = s.focusedCluster && ids.has(s.focusedCluster) ? s.focusedCluster : null
            const expanded = s.expanded.filter((id) => ids.has(id))
            return {
              clusters: merged,
              liveClusters: live,
              focusedCluster: focused,
              expanded: expanded.length === s.expanded.length ? s.expanded : expanded,
              loadError: null,
              loaded: true,
            }
          })
        } catch (e) {
          set({ loadError: toSparError(e), loaded: true })
        } finally {
          inFlight--
          if (inFlight === 0) seenFromEvents = new Map()
        }
      },

      async activate(id) {
        set((s) => ({ activation: { id, seq: (s.activation?.seq ?? 0) + 1 } }))
        await get().connect(id, { focus: true })
      },

      async connect(id, opts = {}) {
        const focus = opts.focus ?? true
        set((s) => ({
          connectErrors: { ...s.connectErrors, [id]: undefined },
          focusedCluster: focus ? id : s.focusedCluster,
        }))
        try {
          await transport.call('ConnectCluster', id)
          set((s) => ({
            liveClusters: s.liveClusters.includes(id) ? s.liveClusters : [...s.liveClusters, id],
          }))
        } catch (e) {
          set((s) => ({ connectErrors: { ...s.connectErrors, [id]: toSparError(e) } }))
        }
      },

      async disconnect(id) {
        // Collapse it too: an expanded cluster reconnects (setExpanded).
        set((s) => ({
          liveClusters: s.liveClusters.filter((x) => x !== id),
          expanded: s.expanded.filter((x) => x !== id),
          connectErrors: { ...s.connectErrors, [id]: undefined },
          focusedCluster: s.focusedCluster === id ? null : s.focusedCluster,
          disconnection: { id, seq: (s.disconnection?.seq ?? 0) + 1 },
        }))
        try {
          await transport.call('DisconnectCluster', id)
        } catch (e) {
          set((s) => ({ connectErrors: { ...s.connectErrors, [id]: toSparError(e) } }))
        }
      },

      focus(id) {
        set({ focusedCluster: id })
      },

      setExpanded(id, open) {
        set((s) => {
          const has = s.expanded.includes(id)
          if (open === has) return {}
          return { expanded: open ? [...s.expanded, id] : s.expanded.filter((x) => x !== id) }
        })
        if (open && !get().liveClusters.includes(id)) void get().connect(id, { focus: false })
      },

      setHotbar(ids) {
        const prev = get().hotbar
        const next = [...new Set(ids.filter(Boolean))]
        set({ hotbar: next })
        hotbarSave = hotbarSave.then(async () => {
          try {
            await transport.call('SetHotbar', next)
            set({ hotbarError: null })
          } catch (e) {
            // Roll back only if nothing newer has replaced this order.
            set((s) => (s.hotbar === next ? { hotbar: prev, hotbarError: toSparError(e) } : { hotbarError: toSparError(e) }))
          }
        })
        return hotbarSave
      },

      pin(id) {
        const h = get().hotbar
        return h.includes(id) ? Promise.resolve() : get().setHotbar([...h, id])
      },

      unpin(id) {
        const h = get().hotbar
        return h.includes(id) ? get().setHotbar(h.filter((x) => x !== id)) : Promise.resolve()
      },

      async setTags(id, tags) {
        // The backend persists them and emits cluster-state, which updates the row.
        await transport.call('SetClusterTags', id, tags)
      },
    }
  })
}
