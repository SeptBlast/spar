import { create } from 'zustand'
import type { MetricsQuery } from '@/transport/types'

/** The detail types that have charts; containers share the pod's. */
export type ChartKind = 'pod' | 'node'
export type ChartRange = MetricsQuery['range']

export const initialChartState = () => ({
  range: { pod: '1h', node: '1h' } as Record<ChartKind, ChartRange>,
  /** Counts Refresh presses. */
  tick: { pod: 0, node: 0 } as Record<ChartKind, number>,
})

/** The chart range of each detail type, kept for the session. */
export const useCharts = create<
  ReturnType<typeof initialChartState> & {
    setRange(kind: ChartKind, range: ChartRange): void
    refresh(kind: ChartKind): void
  }
>()((set) => ({
  ...initialChartState(),
  setRange: (kind, range) => set((s) => ({ range: { ...s.range, [kind]: range } })),
  refresh: (kind) => set((s) => ({ tick: { ...s.tick, [kind]: s.tick[kind] + 1 } })),
}))
