import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import type { MetricsQuery } from '@/transport/types'
import type { ChartKind } from './chartStore'
import { ChartView } from './ChartView'
import { useChart } from './useChart'

/** MetricsPanel is one chart that reads its own data (see useChart). */
export function MetricsPanel({
  kind,
  title,
  query,
}: {
  kind: ChartKind
  title: string
  query: Omit<MetricsQuery, 'range'>
}) {
  const chart = useChart(kind, query)
  if (!useClusterUsable(query.cluster)) return null
  return <ChartView title={title} {...chart} />
}
