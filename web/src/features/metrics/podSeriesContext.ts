import { createContext, useContext } from 'react'
import type { Chart } from './useChart'

export const PodSeries = createContext<{ cpu: Chart; memory: Chart } | null>(null)

/** The CPU and memory charts of the pod being shown. */
export function usePodSeries() {
  const series = useContext(PodSeries)
  if (!series) throw new Error('pod charts need a PodSeriesProvider')
  return series
}
