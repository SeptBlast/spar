/** True on macOS (⌘ is the primary modifier). */
export const isMac =
  typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent)

/** Targets whose keystrokes belong to the user's typing, not to app chords. */
const EDITABLE = 'input, textarea, select, [contenteditable=""], [contenteditable="true"], .monaco-editor, .xterm'

/**
 * chordBlocked reports whether a global shortcut must be ignored: the key
 * was typed into an editable target (inputs, contenteditable, Monaco, xterm)
 * or a dialog is open.
 */
export function chordBlocked(e: KeyboardEvent): boolean {
  const t = e.target
  if (t instanceof Element && (t.closest(EDITABLE) || (t as HTMLElement).isContentEditable === true)) return true
  return document.querySelector('[role="dialog"], [role="alertdialog"]') !== null
}

/**
 * hotbarSlot returns N for the hotbar chord ⌥⌘N (Ctrl+Alt+N off macOS; the
 * other primary modifier is accepted too), else null. `code` is used
 * because Option changes `key` (⌥⌘1 is "¡"). ⌘⇧N is avoided: ⌘⇧3/4/5 are
 * macOS screenshot shortcuts.
 */
export function hotbarSlot(e: KeyboardEvent): number | null {
  if (e.metaKey === e.ctrlKey || !e.altKey || e.shiftKey) return null
  const m = /^Digit([1-9])$/.exec(e.code)
  return m ? Number(m[1]) : null
}

/**
 * historyChord returns 'back' for ⌘[ and 'forward' for ⌘] (Ctrl off macOS;
 * the other primary modifier is accepted too), else null.
 */
export function historyChord(e: KeyboardEvent): 'back' | 'forward' | null {
  if (e.metaKey === e.ctrlKey || e.altKey || e.shiftKey) return null
  if (e.code === 'BracketLeft' || e.key === '[') return 'back'
  if (e.code === 'BracketRight' || e.key === ']') return 'forward'
  return null
}

/**
 * primaryChord reports ⌘<code> on macOS or Ctrl+<code> elsewhere, with
 * exactly the given Shift state and no other modifier.
 */
export function primaryChord(e: KeyboardEvent, code: string, shift = false): boolean {
  const primary = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey
  return primary && !e.altKey && e.shiftKey === shift && e.code === code
}
