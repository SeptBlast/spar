import { usePanes } from '@/state/panes'
import { useVisibleRows } from '@/state/visibleRows'

/**
 * Pane actions shared by the keymap and the palette (spec §6.7). They act
 * on the focused pane and its visible rows.
 */
export type NavAction = 'next' | 'prev' | 'open' | 'close' | 'search'

export function runNav(action: NavAction) {
  const s = usePanes.getState()
  const paneId = s.focused
  const pane = s.panes.find((p) => p.id === paneId)
  if (!pane) return
  switch (action) {
    case 'next':
    case 'prev': {
      if (!pane.gvr) return
      const rows = useVisibleRows.getState().byPane[paneId] ?? []
      if (rows.length === 0) return
      const sel = pane.selection
      const at = sel ? rows.findIndex((r) => r.cluster === sel.cluster && r.namespace === sel.namespace && r.name === sel.name) : -1
      const to = at < 0 ? (action === 'next' ? 0 : rows.length - 1) : Math.min(rows.length - 1, Math.max(0, at + (action === 'next' ? 1 : -1)))
      const r = rows[to]
      s.update(paneId, { selection: { cluster: r.cluster, gvr: pane.gvr, namespace: r.namespace, name: r.name } })
      return
    }
    case 'open':
      if (pane.selection) s.setDetailOpen(true)
      return
    case 'close':
      s.update(paneId, { selection: null })
      return
    case 'search':
      ;[...document.querySelectorAll<HTMLElement>('[data-region="workspace"] [data-pane-id]')]
        .find((el) => el.dataset.paneId === paneId)
        ?.querySelector<HTMLInputElement>('input[aria-label="Search"]')
        ?.focus()
  }
}
