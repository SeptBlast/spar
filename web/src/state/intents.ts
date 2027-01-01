import { create } from 'zustand'

/** An action on a pane's selected object, asked for from the keyboard or palette. */
export type IntentAction = 'edit' | 'logs' | 'shell' | 'delete' | 'diagnose'

export interface Intent {
  paneId: string
  action: IntentAction
  /** Distinguishes repeats of the same action. */
  seq: number
}

/**
 * useIntents carries selection actions (keymap, palette) to the detail
 * panel, which owns the handlers and the guards (spec §6.7). The panel
 * consumes an intent once and clears it.
 */
export const useIntents = create<{
  intent: Intent | null
  send(paneId: string, action: IntentAction): void
  clear(): void
}>()((set, get) => ({
  intent: null,
  send: (paneId, action) => set({ intent: { paneId, action, seq: (get().intent?.seq ?? 0) + 1 } }),
  clear: () => set({ intent: null }),
}))
