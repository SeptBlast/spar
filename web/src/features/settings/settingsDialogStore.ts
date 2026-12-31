import { create } from 'zustand'

interface Target {
  /** Open on the Kubeconfig files tab with this file in the editor. */
  file?: string
  /** Open on this tab. */
  tab?: 'prices'
  /** Open the Prices tab on this cluster's prices. */
  cluster?: string
}

/** Whether the Settings dialog is open (⌘,, ⌘K, the cluster menu and the Cost view), and on what. */
export const useSettingsDialog = create<Target & { open: boolean; show(target?: Target): void; close(): void }>((set) => ({
  open: false,
  show: (target) => set({ open: true, file: target?.file, tab: target?.tab, cluster: target?.cluster }),
  close: () => set({ open: false }),
}))
