import { create } from 'zustand'
import type { Settings } from '@/transport/types'

/**
 * useAppSettings holds the backend settings the UI itself applies: the
 * log tab buffer size, the metrics-server poll interval and the config.yaml
 * load error and warnings. Loaded from GetSettings at startup and replaced after each
 * save; defaults until then.
 */
export const useAppSettings = create<{
  logBufferLines: number
  metricsPollSeconds: number
  /** Counts applies, so a view can read again after a save. */
  revision: number
  configError: string | undefined
  /** The configError banner was closed; not persisted, so it returns on restart. */
  configErrorDismissed: boolean
  configWarnings: string[] | undefined
  /** The warnings notice was closed; not persisted, like configErrorDismissed. */
  configWarningsDismissed: boolean
  apply(s: Pick<Settings, 'logBufferLines' | 'metricsPollSeconds' | 'configError' | 'configWarnings'>): void
  dismissConfigError(): void
  dismissConfigWarnings(): void
}>()((set) => ({
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
  revision: 0,
  configError: undefined,
  configErrorDismissed: false,
  configWarnings: undefined,
  configWarningsDismissed: false,
  apply: ({ logBufferLines, metricsPollSeconds, configError, configWarnings }) =>
    set((s) => ({ logBufferLines, metricsPollSeconds, configError, configWarnings, revision: s.revision + 1 })),
  dismissConfigError: () => set({ configErrorDismissed: true }),
  dismissConfigWarnings: () => set({ configWarningsDismissed: true }),
}))
