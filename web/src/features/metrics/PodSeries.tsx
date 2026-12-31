import type { ReactNode } from 'react'
import { PodSeries } from './podSeriesContext'
import { useChart } from './useChart'

/**
 * PodSeriesProvider reads a pod's CPU and memory once, by container, for the
 * pod's charts and each container's.
 */
export function PodSeriesProvider({
  cluster,
  namespace,
  name,
  children,
}: {
  cluster: string
  namespace: string
  name: string
  children: ReactNode
}) {
  const query = { cluster, target: 'pod', namespace, name } as const
  const cpu = useChart('pod', { ...query, panel: 'cpu' })
  const memory = useChart('pod', { ...query, panel: 'memory' })
  return <PodSeries value={{ cpu, memory }}>{children}</PodSeries>
}
