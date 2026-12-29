import { create } from 'zustand'
import type { ObjectRef } from '@/transport/types'
import type { WorkloadAction } from './workloadActions'

export interface ActionRequest {
  action: WorkloadAction
  /** One object, or several for a bulk action. Never empty. */
  targets: ObjectRef[]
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
  open(action: WorkloadAction, targets: ObjectRef[]): void
  close(): void
}>()((set, get) => ({
  request: null,
  open: (action, targets) => set({ request: { action, targets, seq: (get().request?.seq ?? 0) + 1 } }),
  close: () => set({ request: null }),
}))
