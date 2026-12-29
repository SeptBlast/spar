import { create } from 'zustand'

/**
 * useSavedRevision is bumped whenever the saved forwards change, so an open
 * list reads them again.
 */
export const useSavedRevision = create<{ revision: number; bump(): void }>()((set) => ({
  revision: 0,
  bump: () => set((s) => ({ revision: s.revision + 1 })),
}))
