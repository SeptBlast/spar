import { createStore, type StoreApi } from 'zustand/vanilla'
import { toSparError, type SparError, type Transport } from '@/transport/transport'
import type { ClusterInfo, ClusterState } from '@/transport/types'

/**
 * Cluster rail state (spec §6.2). Several clusters can be live at once:
 * `liveClusters` is the live set, `focusedCluster` the one the workspace is
 * showing. Cluster state (`clusters[].state`) only changes from backend data
 * (ListClusters and cluster-state events), never optimistically.
 */
export interface ClusterStoreState {
  /** Rail order: as ListClusters returned it, new contexts appended. */
  clusters: ClusterInfo[]
  /** Clusters the user has made live, in the order they were added. */
  liveClusters: string[]
  focusedCluster: string | null
  /** Last ConnectCluster error per cluster; cleared on the next attempt. */
  connectErrors: Record<string, SparError | undefined>
  loadError: SparError | null
  loaded: boolean

  /**
   * Subscribe to cluster-state events, then load. Returns an unsubscribe.
   * A "disconnected" event drops the cluster from the live set and schedules
   * a debounced refresh that prunes contexts removed from kubeconfig.
   */
  start(): Promise<() => void>
  /** Reload from ListClusters. */
  refresh(): Promise<void>
  /** Plain click: connect, add to the live set and focus. */
  activate(id: string): Promise<void>
  /**
   * Connect and add to the live set. `focus: false` keeps the current view;
   * Task 26 binds ⌘-click to it.
   */
  connect(id: string, opts?: { focus?: boolean }): Promise<void>
  /** Remove from the live set (Task 26 ⌘-click toggle off). */
  dropLive(id: string): void
  focus(id: string | null): void
}

export type ClusterStore = StoreApi<ClusterStoreState>

/** States in which the backend holds a connection for the cluster. */
const CONNECTED_STATES: ReadonlySet<ClusterState> = new Set(['connecting', 'ready', 'degraded'])

export function isConnectedState(s: ClusterState): boolean {
  return CONNECTED_STATES.has(s)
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
    // such events into one reload that replaces the rail.
    const schedulePrune = () => {
      clearTimeout(pruneTimer)
      pruneTimer = setTimeout(() => {
        pruneTimer = undefined
        void get().refresh()
      }, PRUNE_REFRESH_MS)
    }

    return {
      clusters: [],
      liveClusters: [],
      focusedCluster: null,
      connectErrors: {},
      loadError: null,
      loaded: false,

      async start() {
        const off = transport.onEvent((ev) => {
          if (ev.type !== 'cluster-state' || !ev.cluster) return
          const info = ev.cluster
          if (!get().loaded || inFlight > 0) seenFromEvents.set(info.id, info)
          set((s) => {
            const clusters = upsert(s.clusters, info)
            if (info.state !== 'disconnected') return { clusters }
            return {
              clusters,
              liveClusters: s.liveClusters.filter((id) => id !== info.id),
              focusedCluster: s.focusedCluster === info.id ? null : s.focusedCluster,
            }
          })
          if (info.state === 'disconnected') schedulePrune()
        })
        await get().refresh()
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
            return { clusters: merged, liveClusters: live, focusedCluster: focused, loadError: null, loaded: true }
          })
        } catch (e) {
          set({ loadError: toSparError(e), loaded: true })
        } finally {
          inFlight--
          if (inFlight === 0) seenFromEvents = new Map()
        }
      },

      async activate(id) {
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

      dropLive(id) {
        set((s) => ({
          liveClusters: s.liveClusters.filter((x) => x !== id),
          focusedCluster: s.focusedCluster === id ? null : s.focusedCluster,
        }))
      },

      focus(id) {
        set({ focusedCluster: id })
      },
    }
  })
}
