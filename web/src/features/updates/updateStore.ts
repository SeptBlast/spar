import { create } from 'zustand'
import type { Transport } from '@/transport/transport'
import type { UpdateInfo } from '@/transport/types'

/** Only release pages on GitHub are ever opened. */
export const isReleaseURL = (url: string) => url.startsWith('https://github.com/')

/**
 * useUpdates holds the opt-in update check. checkForUpdates, lastCheckedAt and
 * dismissedVersion are saved with the workspace (state/workspace.ts); the rest
 * lasts for this run.
 */
export const useUpdates = create<{
  checkForUpdates: boolean
  /** When the last check started, in epoch milliseconds. */
  lastCheckedAt: number | undefined
  dismissedVersion: string | undefined
  /** The last successful answer. */
  info: UpdateInfo | undefined
  /** The last check failed. */
  failed: boolean
  checking: boolean
  checkedThisRun: boolean
  setCheckForUpdates(on: boolean): void
  dismiss(version: string): void
  /** Ask the backend once; does nothing while a check is running. */
  check(t: Transport): void
}>()((set, get) => ({
  checkForUpdates: false,
  lastCheckedAt: undefined,
  dismissedVersion: undefined,
  info: undefined,
  failed: false,
  checking: false,
  checkedThisRun: false,
  setCheckForUpdates: (checkForUpdates) => set({ checkForUpdates }),
  dismiss: (dismissedVersion) => set({ dismissedVersion }),
  check: (t) => {
    if (get().checking) return
    // Stamped before the request, so failures count against the hourly limit.
    set({ checking: true, failed: false, checkedThisRun: true, lastCheckedAt: Date.now() })
    t.checkForUpdates().then(
      (info) => set({ info, checking: false }),
      () => set({ failed: true, checking: false }),
    )
  },
}))
