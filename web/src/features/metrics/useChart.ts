import { useCallback, useEffect, useRef } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { usePolledCall } from '@/features/resources/usePolledCall'
import { useAppSettings } from '@/features/settings/appSettings'
import type { SparError } from '@/transport/transport'
import type { MetricsQuery, MetricsSeries } from '@/transport/types'
import { useCharts, type ChartKind } from './chartStore'

/** One chart's last answer. */
export interface Chart {
  data: MetricsSeries | null
  error: SparError | null
}

/**
 * useChart reads one chart from the cluster's Prometheus over the range of its
 * detail type. The last hour is read every metrics poll interval while the
 * window is visible; longer ranges when shown, on a range change and on
 * Refresh. It asks nothing of a cluster that is not connected.
 */
export function useChart(kind: ChartKind, query: Omit<MetricsQuery, 'range'>): Chart {
  const transport = useTransport()
  const usable = useClusterUsable(query.cluster)
  const range = useCharts((s) => s.range[kind])
  const tick = useCharts((s) => s.tick[kind])
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const fetch = useCallback(
    (key: string) => transport.call('QueryMetrics', JSON.parse(key) as MetricsQuery),
    [transport],
  )
  const key = usable ? JSON.stringify({ ...query, range }) : null
  const { data, error, refresh } = usePolledCall(key, fetch, range === '1h' ? pollMs : 0)
  const seen = useRef(tick)
  useEffect(() => {
    if (seen.current === tick) return
    seen.current = tick
    refresh()
  }, [tick, refresh])
  return { data, error }
}
