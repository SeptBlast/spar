import { create } from 'zustand'
import type { GVR, ObjectRef } from '@/transport/types'

/**
 * One workspace pane (spec §6.2): its own cluster, resource type, filters
 * and selection. Task 19 renders exactly one pane; Task 26 adds splitting
 * (up to four) on top of this model without changing its shape.
 *
 * `cluster` is empty until the pane is pinned to a cluster; an empty
 * cluster follows the cluster store's `focusedCluster` (see usePaneCluster).
 * `namespaces` empty means all namespaces.
 */
export type Pane = {
  id: string
  cluster: string
  gvr: GVR | null
  namespaces: string[]
  labelSelector: string
  search: string
  selection: ObjectRef | null
}

export interface PanesState {
  panes: Pane[]
  focused: string
  update(id: string, patch: Partial<Omit<Pane, 'id'>>): void
}

export const FIRST_PANE = 'pane-1'

export function newPane(id: string): Pane {
  return { id, cluster: '', gvr: null, namespaces: [], labelSelector: '', search: '', selection: null }
}

/** The data part of a fresh store: one empty, focused pane. */
export function initialPanesState(): Pick<PanesState, 'panes' | 'focused'> {
  return { panes: [newPane(FIRST_PANE)], focused: FIRST_PANE }
}

export const usePanes = create<PanesState>()((set) => ({
  ...initialPanesState(),
  update(id, patch) {
    set((s) => ({ panes: s.panes.map((p) => (p.id === id ? { ...p, ...patch } : p)) }))
  },
}))

/** usePane selects one pane by id (undefined if it does not exist). */
export function usePane(paneId: string): Pane | undefined {
  return usePanes((s) => s.panes.find((p) => p.id === paneId))
}
