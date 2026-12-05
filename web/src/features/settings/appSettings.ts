import { create } from 'zustand'
import type { Settings } from '@/transport/types'

/**
 * useAppSettings holds the backend settings the UI itself applies: the
 * log tab buffer size and the metrics-server poll interval. Loaded from
 * GetSettings at startup and replaced after each save; defaults until then.
 */
export const useAppSettings = create<{
  logBufferLines: number
  metricsPollSeconds: number
  apply(s: Pick<Settings, 'logBufferLines' | 'metricsPollSeconds'>): void
}>()((set) => ({
  logBufferLines: 100_000,
  metricsPollSeconds: 30,
  apply: ({ logBufferLines, metricsPollSeconds }) => set({ logBufferLines, metricsPollSeconds }),
}))
