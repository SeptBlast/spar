import { create } from 'zustand'
import type { Settings } from '@/transport/types'

/**
 * useAppSettings holds the backend settings the UI itself applies: the
 * log tab buffer size, the metrics-server poll interval and the config.yaml
 * load error. Loaded from GetSettings at startup and replaced after each
 * save; defaults until then.
 */
export const useAppSettings = create<{
  logBufferLines: number
  metricsPollSeconds: number
  configError: string | undefined
  /** The configError banner was closed; not persisted, so it returns on restart. */
  configErrorDismissed: boolean
  apply(s: Pick<Settings, 'logBufferLines' | 'metricsPollSeconds' | 'configError'>): void
  dismissConfigError(): void
}>()((set) => ({
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
  configError: undefined,
  configErrorDismissed: false,
  apply: ({ logBufferLines, metricsPollSeconds, configError }) => set({ logBufferLines, metricsPollSeconds, configError }),
  dismissConfigError: () => set({ configErrorDismissed: true }),
}))
