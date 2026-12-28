/**
 * The one "unsaved edits" gate (spec §6.6). A dirty YAML editor registers a
 * guard; anything that would take the editor off screen goes through
 * confirmLeave, which lets the guard ask first (state/panes.ts does this for
 * every change of the detail panel's object).
 */
export type LeaveGuard = (proceed: () => void) => void

let guard: LeaveGuard | null = null

/** Register the guard; the returned function removes it. */
export function setLeaveGuard(g: LeaveGuard): () => void {
  guard = g
  return () => {
    if (guard === g) guard = null
  }
}

export function hasLeaveGuard(): boolean {
  return guard !== null
}

/** Run `action` now, or after the user agrees to discard unsaved edits. */
export function confirmLeave(action: () => void): void {
  if (guard) guard(action)
  else action()
}
