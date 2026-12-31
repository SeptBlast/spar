import { create } from 'zustand'
import { confirmLeave, hasLeaveGuard } from '@/features/editor/leaveGuard'
import type { GVR, ObjectRef } from '@/transport/types'
import type { Sort } from './rows'

/**
 * What a pane shows: a resource table (`gvr`), or one of the cluster views
 * of the navigation tree (spec §6.4).
 */
export type PaneView =
  | 'resources'
  | 'overview'
  | 'applications'
  | 'helm-releases'
  | 'helm-charts'
  | 'gitops-drift'
  | 'security-posture'
  | 'security-vulnerabilities'
  | 'cost'

/**
 * One workspace pane (spec §6.2): its own cluster, resource type, filters
 * and selection. Task 19 renders exactly one pane; Task 26 adds splitting
 * (up to four) on top of this model without changing its shape.
 *
 * `cluster` is empty until the pane is pinned to a cluster; an empty
 * cluster follows the cluster store's `focusedCluster` (see usePaneCluster).
 * `namespaces` empty means all namespaces. `sort` (null = by name) and
 * `hiddenColumns` are the table's view state, kept here so the workspace
 * can persist them; they belong to one resource type and reset with it.
 */
export type Pane = {
  id: string
  cluster: string
  view: PaneView
  gvr: GVR | null
  namespaces: string[]
  labelSelector: string
  search: string
  selection: ObjectRef | null
  sort: Sort | null
  hiddenColumns: string[]
  /**
   * Columns hidden by default for the resource type (the Pod table's Ready
   * and GPUs, spec §6.5) that the user turned on. Resets with the type.
   */
  shownColumns: string[]
  /**
   * Node table GPU filter chip (spec §6.1): absent or '' all nodes, 'gpu'
   * accelerator nodes, 'family:<family>' one family. Resets with the
   * cluster or resource type.
   */
  gpuFilter?: string
  /**
   * A locked pane keeps its cluster when the user activates another one in
   * the catalog or hotbar. Task 26 sets it; absent means unlocked.
   */
  locked?: boolean
  /**
   * Panes in the same link group share gvr, namespaces and search (compare
   * side by side, spec §4.10); absent means not linked.
   */
  linkGroup?: string
  /**
   * Merged compare mode: the pane's table lists these clusters together
   * (one multi-cluster Subscribe). Absent means just the pane's cluster.
   */
  compareClusters?: string[]
}

/** The most panes the workspace splits into (spec §6.2). */
export const MAX_PANES = 4
/** Narrowest a pane may be dragged (spec §6.2). */
export const MIN_PANE_SIZE = 360

/** Fields linked panes keep equal. */
const LINKED = ['gvr', 'namespaces', 'search'] as const

export interface PanesState {
  panes: Pane[]
  focused: string
  /**
   * Expanded navigation-tree folders per cluster ID (spec §6.4), as node
   * IDs from navModel. Plain data so Task 22 can persist it.
   */
  navExpanded: Record<string, string[]>
  /**
   * Table column widths in px per resource type (columnWidthKey) and
   * column id (spec §6.7). Shared by all panes and kept across type
   * switches; a missing entry uses the column's default width.
   */
  columnWidths: Record<string, Record<string, number>>
  /** Set (or with null, reset) one column's width for a resource type. */
  setColumnWidth(gvr: GVR, column: string, px: number | null): void
  /** Detail panel width in px, clamped to [DETAIL_MIN_WIDTH, DETAIL_MAX_WIDTH]. */
  detailWidth: number
  /** False when the detail panel is collapsed. */
  detailOpen: boolean
  setDetailWidth(px: number): void
  setDetailOpen(open: boolean): void
  /**
   * Patch a pane. Changing `gvr` or `cluster` also resets `sort`,
   * `hiddenColumns`, `shownColumns`, `gpuFilter` and `selection` unless the same patch
   * sets them. Changing `gvr`, `view` or `cluster` outside history (sidebar,
   * catalog) drops the pane's forward history.
   */
  update(id: string, patch: Partial<Omit<Pane, 'id'>>): void
  /** Expand or collapse one navigation-tree folder of a cluster. */
  setNavExpanded(cluster: string, nodeId: string, open: boolean): void
  /** Back/forward stacks per pane id (in memory, not persisted). */
  history: Record<string, PaneHistory | undefined>
  /**
   * Navigate a pane (links, spec §6.5): like update, but the current
   * location is pushed on the back stack (at most HISTORY_LIMIT) and the
   * forward stack is dropped.
   */
  navigate(id: string, patch: Partial<Omit<Pane, 'id'>>): void
  /** Go back one location (⌘[); a no-op with no back history. */
  back(id: string): void
  /** Go forward one location (⌘]); a no-op with no forward history. */
  forward(id: string): void
  canGoBack(id: string): boolean
  canGoForward(id: string): boolean
  /**
   * Close a pane and delete its history; the last pane is never closed.
   * Focus moves to the first remaining pane when the closed one had it.
   */
  closePane(id: string): void
  /**
   * Split a pane: a new pane with the same cluster, view, type and filters
   * (no selection) is added after it and focused. Returns false at
   * MAX_PANES. `dir` sets the workspace direction: 'h' side by side, 'v'
   * stacked.
   */
  split(id: string, dir: 'h' | 'v'): boolean
  /** Focus a pane (the detail panel follows it). */
  focus(id: string): void
  /** Put exactly `paneIds` in link group `groupId` (other members leave it). */
  linkFilters(groupId: string, paneIds: string[]): void
  /** Direction of the split: 'h' panes side by side, 'v' stacked. */
  splitDir: 'h' | 'v'
  /** Pane sizes in px along splitDir; the last pane takes the rest. */
  paneSizes: Record<string, number>
  setPaneSize(id: string, px: number): void
}

export const FIRST_PANE = 'pane-1'

export const DEFAULT_DETAIL_WIDTH = 360
export const DETAIL_MIN_WIDTH = 280
export const DETAIL_MAX_WIDTH = 900
export const COLUMN_MIN_WIDTH = 40
export const COLUMN_MAX_WIDTH = 1200

/** columnWidthKey identifies a resource type for column widths (any version). */
export function columnWidthKey(gvr: Pick<GVR, 'group' | 'resource'>): string {
  return `${gvr.group}/${gvr.resource}`
}

const clamp = (px: number, min: number, max: number) => Math.round(Math.min(max, Math.max(min, px)))

export function newPane(id: string): Pane {
  return {
    id,
    cluster: '',
    view: 'resources',
    gvr: null,
    namespaces: [],
    labelSelector: '',
    search: '',
    selection: null,
    sort: null,
    hiddenColumns: [],
    shownColumns: [],
  }
}

/** The most back (and forward) history entries a pane keeps. */
export const HISTORY_LIMIT = 50

/** A pane's location: everything history restores (all but id and lock). */
export type PaneLocation = Omit<Pane, 'id' | 'locked'>

/** Back and forward stacks of one pane, most recent last. */
export interface PaneHistory {
  back: PaneLocation[]
  forward: PaneLocation[]
}

/** The data part of a fresh store: one empty, focused pane. */
export function initialPanesState(): Pick<
  PanesState,
  'panes' | 'focused' | 'navExpanded' | 'history' | 'columnWidths' | 'detailWidth' | 'detailOpen' | 'splitDir' | 'paneSizes'
> {
  return {
    panes: [newPane(FIRST_PANE)],
    focused: FIRST_PANE,
    navExpanded: {},
    history: {},
    columnWidths: {},
    detailWidth: DEFAULT_DETAIL_WIDTH,
    detailOpen: true,
    splitDir: 'h',
    paneSizes: {},
  }
}

function location(p: Pane): PaneLocation {
  const { id: _id, locked: _locked, ...loc } = p
  return loc
}

function push(stack: PaneLocation[], loc: PaneLocation): PaneLocation[] {
  const next = [...stack, loc]
  return next.length > HISTORY_LIMIT ? next.slice(next.length - HISTORY_LIMIT) : next
}

function sameGVR(a: GVR | null, b: GVR | null): boolean {
  if (!a || !b) return a === b
  return a.group === b.group && a.version === b.version && a.resource === b.resource
}

function patchPane(p: Pane, patch: Partial<Omit<Pane, 'id'>>): Pane {
  const next = { ...p, ...patch }
  const typeChanged = ('gvr' in patch && !sameGVR(p.gvr, next.gvr)) || ('cluster' in patch && p.cluster !== next.cluster)
  if (typeChanged) {
    if (!('sort' in patch)) next.sort = null
    if (!('hiddenColumns' in patch)) next.hiddenColumns = []
    if (!('shownColumns' in patch)) next.shownColumns = []
    if (!('selection' in patch)) next.selection = null
    if (!('gpuFilter' in patch)) delete next.gpuFilter
    // Namespaces belong to a cluster.
    if ('cluster' in patch && p.cluster !== next.cluster && !('namespaces' in patch)) next.namespaces = []
    // Merged compare is set up for one type: a new type or cluster ends it.
    if (!('compareClusters' in patch)) delete next.compareClusters
  }
  // A selection always belongs to a cluster the pane lists: its own, or any
  // of a merged compare.
  if (
    next.selection &&
    next.cluster &&
    next.selection.cluster !== next.cluster &&
    !next.compareClusters?.includes(next.selection.cluster)
  )
    next.selection = null
  return next
}

/**
 * withLinked applies the linked fields of `patch` (applied to pane `id`) to
 * the other panes in its link group.
 */
function withLinked(panes: Pane[], id: string, patch: Partial<Omit<Pane, 'id'>>): Pane[] {
  const group = panes.find((p) => p.id === id)?.linkGroup
  const shared: Partial<Pane> = {}
  for (const k of LINKED) if (k in patch) Object.assign(shared, { [k]: patch[k] })
  if (!group || Object.keys(shared).length === 0) return panes
  return panes.map((p) => (p.id !== id && p.linkGroup === group ? patchPane(p, linkedPatch(p, shared)) : p))
}

/**
 * linkedPatch drops a gvr that only adapts a pane to its own cluster (the
 * type guard: another served version, or not served at all): passed on, two
 * linked clusters serving different versions would switch each other forever.
 */
function linkedPatch(p: Pane, shared: Partial<Pane>): Partial<Pane> {
  const g = shared.gvr
  if (!('gvr' in shared) || (g && !(p.gvr && g.group === p.gvr.group && g.resource === p.gvr.resource))) return shared
  const { gvr: _gvr, ...rest } = shared
  return rest
}

/** What the detail panel shows: the focused pane's selection while open. */
const detailTarget = (s: Pick<PanesState, 'panes' | 'focused' | 'detailOpen'>) => {
  const sel = s.detailOpen ? s.panes.find((p) => p.id === s.focused)?.selection : null
  return sel ? JSON.stringify([s.focused, sel]) : ''
}

let paneSeq = 1
const newPaneId = (taken: Pane[]) => {
  let id: string
  do id = `pane-${++paneSeq}`
  while (taken.some((p) => p.id === id))
  return id
}

export const usePanes = create<PanesState>()((set, get) => {
  // Every change that could take the detail panel's object off screen goes
  // through here: with unsaved edits the user is asked first (and false is
  // returned; the change applies if they agree).
  const change = (fn: (s: PanesState) => Partial<PanesState>): boolean => {
    const s = get()
    const from = detailTarget(s)
    if (hasLeaveGuard() && from && detailTarget({ ...s, ...fn(s) }) !== from) {
      confirmLeave(() => set(fn))
      return false
    }
    set(fn)
    return true
  }
  return {
    ...initialPanesState(),
    update(id, patch) {
      change((s) => {
        const cur = s.panes.find((p) => p.id === id)
        if (!cur) return {}
        const next = patchPane(cur, patch)
        const panes = withLinked(
          s.panes.map((p) => (p.id === id ? next : p)),
          id,
          patch,
        )
        const h = s.history[id]
        const moved = !sameGVR(cur.gvr, next.gvr) || cur.view !== next.view || cur.cluster !== next.cluster
        if (!moved || !h || h.forward.length === 0) return { panes }
        return { panes, history: { ...s.history, [id]: { back: h.back, forward: [] } } }
      })
    },
    closePane(id) {
      change((s) => {
        if (s.panes.length <= 1 || !s.panes.some((p) => p.id === id)) return {}
        const panes = s.panes.filter((p) => p.id !== id)
        const history = { ...s.history }
        delete history[id]
        const paneSizes = { ...s.paneSizes }
        delete paneSizes[id]
        // A group of one is no group.
        const group = s.panes.find((p) => p.id === id)?.linkGroup
        const rest = panes.map((p) =>
          group && p.linkGroup === group && panes.filter((q) => q.linkGroup === group).length < 2 ? { ...p, linkGroup: undefined } : p,
        )
        return { panes: rest, history, paneSizes, focused: s.focused === id ? panes[0].id : s.focused }
      })
    },
    navigate(id, patch) {
      change((s) => {
        const cur = s.panes.find((p) => p.id === id)
        if (!cur) return {}
        const h = s.history[id] ?? { back: [], forward: [] }
        return {
          panes: withLinked(
            s.panes.map((p) => (p.id === id ? patchPane(p, patch) : p)),
            id,
            patch,
          ),
          history: { ...s.history, [id]: { back: push(h.back, location(cur)), forward: [] } },
        }
      })
    },
    back(id) {
      change((s) => {
        const cur = s.panes.find((p) => p.id === id)
        const h = s.history[id]
        if (!cur || !h || h.back.length === 0) return {}
        const to = h.back[h.back.length - 1]
        return {
          panes: withLinked(s.panes.map((p) => (p.id === id ? { ...p, ...to } : p)), id, to),
          history: { ...s.history, [id]: { back: h.back.slice(0, -1), forward: push(h.forward, location(cur)) } },
        }
      })
    },
    forward(id) {
      change((s) => {
        const cur = s.panes.find((p) => p.id === id)
        const h = s.history[id]
        if (!cur || !h || h.forward.length === 0) return {}
        const to = h.forward[h.forward.length - 1]
        return {
          panes: withLinked(s.panes.map((p) => (p.id === id ? { ...p, ...to } : p)), id, to),
          history: { ...s.history, [id]: { back: push(h.back, location(cur)), forward: h.forward.slice(0, -1) } },
        }
      })
    },
    splitDir: 'h',
    paneSizes: {},
    split(id, dir) {
      const s = get()
      const i = s.panes.findIndex((p) => p.id === id)
      if (i < 0 || s.panes.length >= MAX_PANES) return false
      const src = s.panes[i]
      const pane: Pane = { ...src, id: newPaneId(s.panes), selection: null, linkGroup: undefined, locked: undefined, compareClusters: undefined }
      const panes = [...s.panes.slice(0, i + 1), pane, ...s.panes.slice(i + 1)]
      // Sizes are per direction: a new direction starts evenly.
      return change(() => ({ panes, focused: pane.id, splitDir: dir, paneSizes: dir === s.splitDir ? s.paneSizes : {} }))
    },
    focus(id) {
      if (get().panes.some((p) => p.id === id)) change(() => ({ focused: id }))
    },
    linkFilters(groupId, paneIds) {
      set((s) => {
        const lead = s.panes.find((p) => p.id === paneIds[0])
        const linked = paneIds.length > 1
        return {
          panes: s.panes.map((p) => {
            if (linked && paneIds.includes(p.id)) {
              const shared = lead ? { gvr: lead.gvr, namespaces: lead.namespaces, search: lead.search } : {}
              return { ...p, ...shared, linkGroup: groupId }
            }
            return p.linkGroup === groupId ? { ...p, linkGroup: undefined } : p
          }),
        }
      })
    },
    setPaneSize: (id, px) => set((s) => ({ paneSizes: { ...s.paneSizes, [id]: Math.max(MIN_PANE_SIZE, Math.round(px)) } })),
    canGoBack(id) {
      return (get().history[id]?.back.length ?? 0) > 0
    },
    canGoForward(id) {
      return (get().history[id]?.forward.length ?? 0) > 0
    },
    setColumnWidth(gvr, column, px) {
      set((s) => {
        const key = columnWidthKey(gvr)
        const cur = { ...s.columnWidths[key] }
        if (px === null) delete cur[column]
        else cur[column] = clamp(px, COLUMN_MIN_WIDTH, COLUMN_MAX_WIDTH)
        return { columnWidths: { ...s.columnWidths, [key]: cur } }
      })
    },
    setDetailWidth: (px) => set({ detailWidth: clamp(px, DETAIL_MIN_WIDTH, DETAIL_MAX_WIDTH) }),
    setDetailOpen: (open) => void change(() => ({ detailOpen: open })),
    setNavExpanded(cluster, nodeId, open) {
      set((s) => {
        const cur = s.navExpanded[cluster] ?? []
        if (cur.includes(nodeId) === open) return {}
        const next = open ? [...cur, nodeId] : cur.filter((x) => x !== nodeId)
        return { navExpanded: { ...s.navExpanded, [cluster]: next } }
      })
    },
  }
})

/** usePane selects one pane by id (undefined if it does not exist). */
export function usePane(paneId: string): Pane | undefined {
  return usePanes((s) => s.panes.find((p) => p.id === paneId))
}
