import { createStore, type StoreApi } from 'zustand/vanilla'
import { isUsable, type ClusterStore } from '@/features/clusters/clusterStore'
import { RingBuffer } from '@/features/logs/ringBuffer'
import { useAppSettings } from '@/features/settings/appSettings'
import { toSparError, type Transport } from '@/transport/transport'
import type { ApiError, ObjectRef, SparEvent } from '@/transport/types'

/** Lines a log tab keeps (spec §6.7, a setting): older lines are dropped. */
const logCapacity = () => useAppSettings.getState().logBufferLines
/** Lines of history a new log tab asks the API server for (spec §5.1). */
export const DEFAULT_TAIL_LINES = 1000
/** Characters of shell output kept for a terminal that mounts late. */
const EXEC_BACKLOG = 1 << 20
/** Sessions whose early events (before Open* resolved) are held. */
const ORPHAN_SESSIONS = 32

export const DEFAULT_DOCK_HEIGHT = 224
export const MIN_DOCK_HEIGHT = 120
export const MAX_DOCK_HEIGHT = 2000

/** A container a dock tab can switch to; init and sidecars included. */
export interface ContainerOption {
  name: string
  kind: 'init' | 'sidecar' | 'main'
}

/** What to open: a pod container on a cluster. */
export interface OpenTarget {
  cluster: string
  namespace: string
  pod: string
  container: string
  containers: ContainerOption[]
  /** Shell only: run this instead of the default shell (/bin/bash, then /bin/sh). */
  command?: string[]
}

/**
 * idle: never opened in this run (restored from a saved layout) — the pane
 * offers Reconnect, sessions are never auto-restored. opening: Open* is in
 * flight. live: the session is streaming. ended: closed, with `error` when
 * it failed.
 */
export type TabStatus = 'idle' | 'opening' | 'live' | 'ended'

export interface DockTab {
  id: string
  kind: 'logs' | 'exec' | 'drain'
  title: string
  cluster: string
  sessionId: string | null
  ref: ObjectRef
  container: string
  containers: ContainerOption[]
  /** Logs only: the previous container instance's logs. */
  previous: boolean
  /** Logs only: ask the API server for timestamps. */
  timestamps: boolean
  /** Logs only: history lines to start with; 0 means all. */
  tailLines: number
  /** Logs only: only lines this recent, in seconds; 0 means any age. */
  sinceSeconds: number
  /** Drain only: the user cancelled it. */
  cancelled?: boolean
  /** Shell only: a custom command; absent runs the default shell. */
  command?: string[]
  status: TabStatus
  error: ApiError | null
  /** Bumped on every (re)open; panes reset their view when it changes. */
  epoch: number
}

/** The serialisable part of the dock (Task 22 persists it). No sessions. */
export interface DockSnapshot {
  open: boolean
  height: number
  active: string | null
  tabs: (Pick<DockTab, 'id' | 'kind' | 'title' | 'cluster' | 'ref' | 'container' | 'containers' | 'previous' | 'timestamps' | 'command'> &
    // Saved only when not the default.
    Partial<Pick<DockTab, 'tailLines' | 'sinceSeconds'>>)[]
}

/** A chunk delivered to a pane: new log lines or shell output; null = reset. */
export type DockChunk = { lines?: string[]; data?: string } | null

export interface DockState {
  tabs: DockTab[]
  active: string | null
  open: boolean
  height: number

  /** Open a following log tab and its session; returns the tab id. */
  openLogs(target: OpenTarget): Promise<string>
  /** Open a shell tab (bash, falling back to sh) and its session. */
  openExec(target: OpenTarget): Promise<string>
  /** Open a tab following a node drain session already started by Drain. */
  openDrain(node: ObjectRef, sessionId: string): string
  /** Stop a running drain; the node stays cordoned. */
  cancelDrain(tabId: string): void
  /** Re-open a tab's session with the same options (Reconnect). */
  reconnect(tabId: string): Promise<void>
  /** Re-open a log tab's stream with changed options; the buffer is cleared. */
  restartLogs(
    tabId: string,
    patch: Partial<Pick<DockTab, 'container' | 'previous' | 'timestamps' | 'tailLines' | 'sinceSeconds'>>,
  ): Promise<void>
  /** Remove a tab and close its session. */
  close(tabId: string): void
  setActive(tabId: string): void
  toggle(): void
  setOpen(open: boolean): void
  setHeight(px: number): void
  /** Send keystrokes to an exec tab's session. */
  input(tabId: string, data: string): void
  /** Resize an exec tab's terminal. */
  resize(tabId: string, cols: number, rows: number): void

  /** The log buffer of a tab (a new buffer after each restart). */
  logs(tabId: string): RingBuffer<string>
  /** Shell output not yet trimmed, for a terminal that mounts late. */
  execBacklog(tabId: string): string
  /** Notify on new data for a tab; null means the stream restarted. */
  subscribeData(tabId: string, cb: (chunk: DockChunk) => void): () => void

  serialize(): DockSnapshot
  /** Restore a snapshot: tabs come back idle, never reconnected. */
  hydrate(snap: DockSnapshot): void
}

export type DockStore = StoreApi<DockState>

const PODS = { group: '', version: 'v1', resource: 'pods' }

let tabSeq = 0
const newTabId = () => `dock-${Date.now().toString(36)}-${++tabSeq}`

const clampHeight = (px: number) => Math.round(Math.min(MAX_DOCK_HEIGHT, Math.max(MIN_DOCK_HEIGHT, px)))

/**
 * createDockStore is the bottom dock's state (spec §6.7): tabs of log
 * streams and shells, each bound to a backend session. It listens to
 * session-data and session-closed events for the app's lifetime. Event
 * data never goes through React state: log lines land in a per-tab
 * RingBuffer and shell output in a capped backlog, and panes subscribe for
 * change notifications. Sessions are only opened on usable clusters
 * (never connecting implicitly) and exec is refused on read-only clusters
 * before calling the backend, which refuses it again.
 */
export function createDockStore(t: Transport, clusters: ClusterStore): DockStore {
  const logBuffers = new Map<string, RingBuffer<string>>()
  const execOut = new Map<string, { chunks: string[]; size: number }>()
  const listeners = new Map<string, Set<(c: DockChunk) => void>>()
  /** sessionId → the tab and epoch it belongs to. */
  const owners = new Map<string, { tabId: string; epoch: number }>()
  /** Events for sessions whose Open* has not resolved yet. */
  const orphans = new Map<string, SparEvent[]>()
  /** Sessions we closed or saw close: their late events are dropped. */
  const retired = new Set<string>()

  const notify = (tabId: string, c: DockChunk) => {
    for (const cb of [...(listeners.get(tabId) ?? [])]) cb(c)
  }

  const store = createStore<DockState>()((set, get) => {
    const tab = (id: string) => get().tabs.find((x) => x.id === id)
    const patch = (id: string, p: Partial<DockTab>) =>
      set((s) => ({ tabs: s.tabs.map((x) => (x.id === id ? { ...x, ...p } : x)) }))

    const retire = (sessionId: string | null) => {
      if (!sessionId) return
      owners.delete(sessionId)
      orphans.delete(sessionId)
      retired.add(sessionId)
      if (retired.size > 1024) retired.delete(retired.values().next().value as string)
      t.call('CloseSession', sessionId).catch(() => {
        // Already gone: session-closed was (or will be) emitted.
      })
    }

    const resetBuffers = (x: DockTab) => {
      if (x.kind !== 'exec') logBuffers.set(x.id, new RingBuffer<string>(logCapacity()))
      else execOut.set(x.id, { chunks: [], size: 0 })
    }

    /** (Re)open the session of tab `id` with its current options. */
    const start = async (id: string) => {
      const x = tab(id)
      // A drain is started once, from its confirmation dialog.
      if (!x || x.kind === 'drain') return
      retire(x.sessionId)
      const epoch = x.epoch + 1
      resetBuffers(x)
      notify(id, null)

      const cs = clusters.getState()
      const info = cs.clusters.find((c) => c.id === x.cluster)
      let refusal: ApiError | null = null
      if (!isUsable(cs, x.cluster)) refusal = { code: 'unreachable', message: 'Cluster is not connected' }
      else if (x.kind === 'exec' && info?.tags.readOnly) refusal = { code: 'forbidden', message: 'Cluster is read-only' }
      if (refusal) {
        patch(id, { epoch, sessionId: null, status: 'ended', error: refusal })
        return
      }

      patch(id, { epoch, sessionId: null, status: 'opening', error: null })
      const { ref, container } = x
      let sessionId: string
      try {
        sessionId =
          x.kind === 'logs'
            ? await t.call('OpenLogs', {
                cluster: x.cluster,
                namespace: ref.namespace,
                pod: ref.name,
                container,
                follow: true,
                previous: x.previous,
                timestamps: x.timestamps,
                ...(x.tailLines > 0 && { tailLines: x.tailLines }),
                ...(x.sinceSeconds > 0 && { sinceSeconds: x.sinceSeconds }),
              })
            : await t.call('OpenExec', { cluster: x.cluster, namespace: ref.namespace, pod: ref.name, container, command: x.command ?? [] })
      } catch (e) {
        const err = toSparError(e)
        if (tab(id)?.epoch === epoch) patch(id, { status: 'ended', error: { code: err.code, message: err.message } })
        return
      }
      // The tab was closed or restarted while opening: drop this session.
      if (tab(id)?.epoch !== epoch) {
        retire(sessionId)
        return
      }
      adopt(id, epoch, sessionId)
    }

    /** Bind a started session to its tab and replay what arrived early. */
    const adopt = (id: string, epoch: number, sessionId: string) => {
      owners.set(sessionId, { tabId: id, epoch })
      patch(id, { sessionId, status: 'live' })
      const early = orphans.get(sessionId)
      orphans.delete(sessionId)
      for (const ev of early ?? []) deliver(ev)
    }

    const open = async (kind: DockTab['kind'], target: OpenTarget) => {
      const id = newTabId()
      const x: DockTab = {
        id,
        kind,
        title: target.command?.length ? `${target.pod}/${target.container} $ ${target.command.join(' ')}` : `${target.pod}/${target.container}`,
        cluster: target.cluster,
        sessionId: null,
        ref: { cluster: target.cluster, gvr: PODS, namespace: target.namespace, name: target.pod },
        container: target.container,
        containers: target.containers,
        ...(target.command?.length && { command: target.command }),
        previous: false,
        timestamps: false,
        tailLines: DEFAULT_TAIL_LINES,
        sinceSeconds: 0,
        status: 'opening',
        error: null,
        epoch: 0,
      }
      set((s) => ({ tabs: [...s.tabs, x], active: id, open: true }))
      await start(id)
      return id
    }

    return {
      tabs: [],
      active: null,
      open: false,
      height: DEFAULT_DOCK_HEIGHT,

      openLogs: (target) => open('logs', target),
      openExec: (target) => open('exec', target),
      reconnect: (id) => start(id),

      openDrain(node, sessionId) {
        const id = newTabId()
        const x: DockTab = {
          id,
          kind: 'drain',
          title: `drain ${node.name}`,
          cluster: node.cluster,
          sessionId: null,
          ref: node,
          container: '',
          containers: [],
          previous: false,
          timestamps: false,
          tailLines: DEFAULT_TAIL_LINES,
          sinceSeconds: 0,
          status: 'opening',
          error: null,
          epoch: 0,
        }
        resetBuffers(x)
        set((s) => ({ tabs: [...s.tabs, x], active: id, open: true }))
        adopt(id, x.epoch, sessionId)
        return id
      },

      cancelDrain(id) {
        const x = tab(id)
        if (x?.kind !== 'drain' || x.status !== 'live') return
        retire(x.sessionId)
        patch(id, { sessionId: null, status: 'ended', cancelled: true })
      },

      async restartLogs(id, p) {
        const x = tab(id)
        if (!x || x.kind !== 'logs') return
        const container = p.container ?? x.container
        patch(id, { ...p, title: `${x.ref.name}/${container}` })
        await start(id)
      },

      close(id) {
        const x = tab(id)
        if (!x) return
        retire(x.sessionId)
        logBuffers.delete(id)
        execOut.delete(id)
        listeners.delete(id)
        set((s) => {
          const i = s.tabs.findIndex((y) => y.id === id)
          const tabs = s.tabs.filter((y) => y.id !== id)
          const active = s.active === id ? (tabs[Math.min(i, tabs.length - 1)]?.id ?? null) : s.active
          return { tabs, active }
        })
      },

      setActive: (id) => set({ active: id }),
      toggle: () => set((s) => ({ open: !s.open })),
      setOpen: (o) => set({ open: o }),
      setHeight: (px) => set({ height: clampHeight(px) }),

      input(id, data) {
        const x = tab(id)
        if (x?.kind !== 'exec' || x.status !== 'live' || !x.sessionId) return
        t.call('SessionInput', x.sessionId, data).catch(() => {})
      },

      resize(id, cols, rows) {
        const x = tab(id)
        if (x?.kind !== 'exec' || x.status !== 'live' || !x.sessionId || cols < 1 || rows < 1) return
        t.call('SessionResize', x.sessionId, cols, rows).catch(() => {})
      },

      logs(id) {
        let b = logBuffers.get(id)
        if (!b) {
          b = new RingBuffer<string>(logCapacity())
          logBuffers.set(id, b)
        }
        return b
      },

      execBacklog: (id) => execOut.get(id)?.chunks.join('') ?? '',

      subscribeData(id, cb) {
        let set = listeners.get(id)
        if (!set) listeners.set(id, (set = new Set()))
        set.add(cb)
        return () => {
          listeners.get(id)?.delete(cb)
        }
      },

      serialize() {
        const s = get()
        return {
          open: s.open,
          height: s.height,
          active: s.active,
          // A drain cannot be reopened, so its tab is not saved.
          tabs: s.tabs.filter((x) => x.kind !== 'drain').map(({ id, kind, title, cluster, ref, container, containers, previous, timestamps, command, tailLines, sinceSeconds }) => ({
            ...(tailLines !== DEFAULT_TAIL_LINES && { tailLines }),
            ...(sinceSeconds > 0 && { sinceSeconds }),
            id,
            kind,
            title,
            cluster,
            ref,
            container,
            containers,
            previous,
            timestamps,
            ...(command && { command }),
          })),
        }
      },

      hydrate(snap) {
        for (const x of get().tabs) retire(x.sessionId)
        // A saved layout may be old or hand-edited: fall back to the defaults.
        const count = (v: unknown, fallback: number) => (typeof v === 'number' && Number.isInteger(v) && v >= 0 ? v : fallback)
        const tabs: DockTab[] = snap.tabs.map((x) => ({
          ...x,
          tailLines: count(x.tailLines, DEFAULT_TAIL_LINES),
          sinceSeconds: count(x.sinceSeconds, 0),
          sessionId: null,
          status: 'idle',
          error: null,
          epoch: 0,
        }))
        set({
          tabs,
          open: snap.open,
          height: clampHeight(snap.height),
          active: tabs.some((x) => x.id === snap.active) ? snap.active : (tabs[0]?.id ?? null),
        })
      },
    }
  })

  function deliver(ev: SparEvent) {
    if (ev.type !== 'session-data' && ev.type !== 'session-closed') return
    const owner = owners.get(ev.sessionId)
    if (!owner) {
      if (retired.has(ev.sessionId)) return
      // Open* has not resolved yet: hold the event until it does.
      const q = orphans.get(ev.sessionId) ?? []
      q.push(ev)
      orphans.set(ev.sessionId, q)
      while (orphans.size > ORPHAN_SESSIONS) orphans.delete(orphans.keys().next().value as string)
      return
    }
    const x = store.getState().tabs.find((y) => y.id === owner.tabId)
    if (!x || x.epoch !== owner.epoch) return

    if (ev.type === 'session-closed') {
      owners.delete(ev.sessionId)
      retired.add(ev.sessionId)
      store.setState((s) => ({
        tabs: s.tabs.map((y) => (y.id === x.id ? { ...y, status: 'ended', sessionId: null, error: ev.error ?? null } : y)),
      }))
      notify(x.id, {})
      return
    }
    if (x.kind !== 'exec' && ev.lines?.length) {
      store.getState().logs(x.id).push(ev.lines)
      notify(x.id, { lines: ev.lines })
    } else if (x.kind === 'exec' && ev.data) {
      const out = execOut.get(x.id) ?? { chunks: [], size: 0 }
      out.chunks.push(ev.data)
      out.size += ev.data.length
      while (out.size > EXEC_BACKLOG && out.chunks.length > 1) out.size -= out.chunks.shift()!.length
      execOut.set(x.id, out)
      notify(x.id, { data: ev.data })
    }
  }

  t.onEvent(deliver)
  return store
}
