import { create } from 'zustand'

/** Collapsed Overview sections by title: shared by every cluster, kept for the session. */
export const useCollapsedSections = create<{ closed: Record<string, boolean>; toggle(title: string): void }>()((set) => ({
  closed: {},
  toggle: (title) => set((s) => ({ closed: { ...s.closed, [title]: !s.closed[title] } })),
}))
