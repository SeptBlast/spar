import { create } from 'zustand'
import type { ObjectRef } from '@/transport/types'
import type { WorkloadAction } from './workloadActions'

/** An action with a dialog: a workload or node action, or a pod's debug container. */
export type DialogAction = WorkloadAction | 'debug'

export interface ActionRequest {
  action: DialogAction
  /** One object, or several for a bulk action. Never empty. */
  targets: ObjectRef[]
  /** Port forward only: the port to preselect. */
  port?: string
  /** Distinguishes repeats, so each request gets a fresh dialog. */
  seq: number
}

/**
 * useActionRequest carries an action from the detail panel, the row menu,
 * bulk selection or the palette to WorkloadActionHost, which owns the
 * dialogs.
 */
export const useActionRequest = create<{
  request: ActionRequest | null
  open(action: DialogAction, targets: ObjectRef[], port?: string): void
  close(): void
}>()((set, get) => ({
  request: null,
  open: (action, targets, port) => set({ request: { action, targets, port, seq: (get().request?.seq ?? 0) + 1 } }),
  close: () => set({ request: null }),
}))
