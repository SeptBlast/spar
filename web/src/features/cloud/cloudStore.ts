import { create } from 'zustand'

/** Whether the cloud discovery dialog is open (catalog button and ⌘K). */
export const useCloudDialog = create<{ open: boolean; setOpen(open: boolean): void }>((set) => ({
  open: false,
  setOpen: (open) => set({ open }),
}))
