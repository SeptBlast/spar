import { useEffect } from 'react'
import { chordBlocked, historyChord } from '@/features/catalog/keyboard'
import { usePanes } from '@/state/panes'

/** usePaneHistoryKeys binds ⌘[ / ⌘] to back/forward in the focused pane. */
export function usePaneHistoryKeys() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const dir = historyChord(e)
      if (dir === null || chordBlocked(e)) return
      e.preventDefault()
      const s = usePanes.getState()
      if (dir === 'back') s.back(s.focused)
      else s.forward(s.focused)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [])
}
