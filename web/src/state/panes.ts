import { create } from 'zustand'
import type { GVR, ObjectRef } from '@/transport/types'
import type { Sort } from './rows'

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
  gvr: GVR | null
  namespaces: string[]
  labelSelector: string
  search: string
  selection: ObjectRef | null
  sort: Sort | null
  hiddenColumns: string[]
}

export interface PanesState {
  panes: Pane[]
  focused: string
  /**
   * Patch a pane. Changing `gvr` or `cluster` also resets `sort`,
   * `hiddenColumns` and `selection` unless the same patch sets them.
   */
  update(id: string, patch: Partial<Omit<Pane, 'id'>>): void
}

export const FIRST_PANE = 'pane-1'

export function newPane(id: string): Pane {
  return {
    id,
    cluster: '',
    gvr: null,
    namespaces: [],
    labelSelector: '',
    search: '',
    selection: null,
    sort: null,
    hiddenColumns: [],
  }
}

/** The data part of a fresh store: one empty, focused pane. */
export function initialPanesState(): Pick<PanesState, 'panes' | 'focused'> {
  return { panes: [newPane(FIRST_PANE)], focused: FIRST_PANE }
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
    if (!('selection' in patch)) next.selection = null
  }
  return next
}

export const usePanes = create<PanesState>()((set) => ({
  ...initialPanesState(),
  update(id, patch) {
    set((s) => ({ panes: s.panes.map((p) => (p.id === id ? patchPane(p, patch) : p)) }))
  },
}))

/** usePane selects one pane by id (undefined if it does not exist). */
export function usePane(paneId: string): Pane | undefined {
  return usePanes((s) => s.panes.find((p) => p.id === paneId))
}
