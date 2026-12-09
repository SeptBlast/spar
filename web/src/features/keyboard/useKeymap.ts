import { useEffect, useRef } from 'react'
import { chordBlocked, primaryChord } from '@/features/catalog/keyboard'
import { useTheme } from '@/features/theme/theme'
import { useIntents, type IntentAction } from '@/state/intents'
import { usePanes } from '@/state/panes'
import { runNav, type NavAction } from './keyActions'

const NAV_KEYS: Record<string, NavAction> = { j: 'next', k: 'prev', Enter: 'open', Escape: 'close', '/': 'search' }
const ACTION_KEYS: Record<string, IntentAction> = { e: 'edit', l: 'logs', s: 'shell' }
/** Enter on these activates them, not "open details". */
const ACTIVATABLE = 'button, a[href], summary, [role="button"], [role="tab"], [role="treeitem"], [role="separator"], [role="option"], [role="menuitem"]'

/**
 * useKeymap binds the app keys (spec §6.7): ⌘K palette and ⌘⇧D debug
 * panel from anywhere; j/k move the selection, Enter opens details, Esc
 * closes them, / focuses search, e/l/s/Ctrl+D edit, logs, shell and
 * delete the selection. ⌘, opens Settings. Plain keys are ignored while typing (inputs,
 * Monaco, xterm) or while a dialog is open. The palette lists the same
 * bindings (commands.ts SHORTCUTS).
 */
export function useKeymap(handlers: { onPalette(): void; onDebug(): void; onSettings?(): void }) {
  const h = useRef(handlers)
  useEffect(() => {
    h.current = handlers
  })

  useEffect(() => {
    const onChord = (e: KeyboardEvent) => {
      if (primaryChord(e, 'KeyK')) {
        e.preventDefault()
        h.current.onPalette()
        return
      }
      // Text size: ⌘= (or ⌘+) larger, ⌘- smaller, ⌘0 reset.
      const zoom =
        primaryChord(e, 'Equal') || primaryChord(e, 'Equal', true)
          ? 1
          : primaryChord(e, 'Minus')
            ? -1
            : primaryChord(e, 'Digit0')
              ? 0
              : null
      if (zoom !== null) {
        e.preventDefault()
        useTheme.getState().zoom(zoom)
        return
      }
      // Settings and the debug panel open from anywhere, even while typing.
      if (primaryChord(e, 'Comma') && h.current.onSettings) {
        e.preventDefault()
        h.current.onSettings()
        return
      }
      if (primaryChord(e, 'KeyD', true)) {
        e.preventDefault()
        h.current.onDebug()
        return
      }
      // Panes: ⌘\ split side by side (⌘⇧\ stacked), ⌘1–⌘4 focus, ⌘W close.
      // Not while typing or in a dialog: closing a pane would drop unsaved
      // YAML edits, and editors keep their own meaning for these keys.
      if (chordBlocked(e)) return
      const panes = usePanes.getState()
      if (primaryChord(e, 'Backslash') || primaryChord(e, 'Backslash', true)) {
        e.preventDefault()
        panes.split(panes.focused, e.shiftKey ? 'v' : 'h')
        return
      }
      const digit = /^Digit([1-4])$/.exec(e.code)
      if (digit && primaryChord(e, e.code)) {
        const p = panes.panes[Number(digit[1]) - 1]
        if (p) {
          e.preventDefault()
          panes.focus(p.id)
        }
        return
      }
      // The dock owns ⌘W while focus is inside it (its tabs).
      const inDock = e.target instanceof Element && e.target.closest('[data-region="dock"]')
      if (primaryChord(e, 'KeyW') && !inDock && panes.panes.length > 1) {
        e.preventDefault()
        panes.closePane(panes.focused)
        return
      }
    }
    // Plain keys run after the focused component's own handlers (bubble
    // phase): a key it handled (defaultPrevented) is left alone.
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.metaKey || e.altKey || chordBlocked(e)) return

      let action: IntentAction | undefined
      if (e.ctrlKey) {
        if (e.key.toLowerCase() !== 'd' || e.shiftKey) return
        action = 'delete'
      } else action = ACTION_KEYS[e.key]
      if (action) {
        const s = usePanes.getState()
        if (!s.panes.find((p) => p.id === s.focused)?.selection) return
        e.preventDefault()
        if (!s.detailOpen) s.setDetailOpen(true)
        useIntents.getState().send(s.focused, action)
        return
      }
      const nav = e.ctrlKey || e.shiftKey ? undefined : NAV_KEYS[e.key]
      if (!nav) return
      if (nav === 'open' && e.target instanceof Element && e.target.closest(ACTIVATABLE)) return
      e.preventDefault()
      runNav(nav)
    }
    // Capture phase: ⌘K must also work while xterm has focus.
    window.addEventListener('keydown', onChord, true)
    window.addEventListener('keydown', onKey)
    return () => {
      window.removeEventListener('keydown', onChord, true)
      window.removeEventListener('keydown', onKey)
    }
  }, [])
}
