import { useCallback, useEffect, useRef } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { useCharts, type ChartKind } from '@/features/metrics/chartStore'
import { usePolledCall } from '@/features/resources/usePolledCall'
import { useAppSettings } from '@/features/settings/appSettings'

/**
 * useGpuMetrics reads the DCGM GPUs of a node (node '': of the cluster) every
 * metrics poll interval while the window is visible, and on Refresh of the
 * detail's charts. It asks nothing of a cluster that is not connected.
 */
export function useGpuMetrics(kind: ChartKind, cluster: string, node: string) {
  const transport = useTransport()
  const usable = useClusterUsable(cluster)
  const tick = useCharts((s) => s.tick[kind])
  const pollMs = useAppSettings((s) => s.metricsPollSeconds) * 1000
  const fetch = useCallback(
    (key: string) => {
      const [cluster, node] = JSON.parse(key) as [string, string]
      return transport.call('GPUMetrics', cluster, node)
    },
    [transport],
  )
  const { data, error, refresh } = usePolledCall(usable ? JSON.stringify([cluster, node]) : null, fetch, pollMs)
  const seen = useRef(tick)
  useEffect(() => {
    if (seen.current === tick) return
    seen.current = tick
    refresh()
  }, [tick, refresh])
  return { usable, data, error }
}
