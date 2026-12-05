import { create } from 'zustand'
import type { Row } from '@/transport/types'

/**
 * useVisibleRows holds each pane's table rows in display order (sorted and
 * filtered), published by ResourceTable, for j/k and the palette's object
 * jump. Display data only; not persisted.
 */
export const useVisibleRows = create<{
  byPane: Record<string, Row[]>
  set(paneId: string, rows: Row[]): void
}>()((set) => ({
  byPane: {},
  set: (paneId, rows) => set((s) => ({ byPane: { ...s.byPane, [paneId]: rows } })),
}))
