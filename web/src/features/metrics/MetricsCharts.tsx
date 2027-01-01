import { useMemo } from 'react'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import type { MetricsQuery } from '@/transport/types'
import type { ChartKind } from './chartStore'
import { ChartView } from './ChartView'
import { MetricsPanel } from './MetricsPanel'
import { usePodSeries } from './podSeriesContext'
import { RangePicker } from './RangePicker'
import type { Chart } from './useChart'

type UsagePanel = 'cpu' | 'memory' | 'network' | 'filesystem'
const TITLES: Record<UsagePanel, string> = {
  cpu: 'CPU',
  memory: 'Memory',
  network: 'Network',
  filesystem: 'Filesystem',
}
const ALL: UsagePanel[] = ['cpu', 'memory', 'network', 'filesystem']

function Panels({
  kind,
  panels,
  query,
}: {
  kind: ChartKind
  panels: UsagePanel[]
  query: Omit<MetricsQuery, 'range' | 'panel'>
}) {
  return panels.map((panel) => <MetricsPanel key={panel} kind={kind} title={TITLES[panel]} query={{ ...query, panel }} />)
}

/** The range picker and charts of a pod's detail, inside a PodSeriesProvider. */
export function PodCharts({ cluster, namespace, name }: { cluster: string; namespace: string; name: string }) {
  const { cpu, memory } = usePodSeries()
  if (!useClusterUsable(cluster)) return null
  return (
    <div className="grid gap-2">
      <RangePicker kind="pod" />
      <ChartView title={TITLES.cpu} {...cpu} />
      <ChartView title={TITLES.memory} {...memory} />
      <Panels kind="pod" panels={['network', 'filesystem']} query={{ cluster, target: 'pod', namespace, name }} />
    </div>
  )
}

/** One container's part of a pod chart. */
function ContainerChart({ title, chart, container }: { title: string; chart: Chart; container: string }) {
  const data = useMemo(() => {
    if (!chart.data) return null
    const series = (chart.data.series ?? []).filter((s) => s.labels?.container === container)
    const cut = series.length === 0 && chart.data.truncated
    return {
      ...chart.data,
      series,
      truncated: false,
      note: cut ? 'Not among the series shown: the pod has too many containers.' : undefined,
    }
  }, [chart.data, container])
  return <ChartView title={title} data={data} error={chart.error} />
}

/** One container's charts, inside a PodSeriesProvider; they follow the pod's range picker. */
export function ContainerCharts({ container }: { container: string }) {
  const { cpu, memory } = usePodSeries()
  return (
    <>
      <ContainerChart title={TITLES.cpu} chart={cpu} container={container} />
      <ContainerChart title={TITLES.memory} chart={memory} container={container} />
    </>
  )
}

/** The range picker and charts of a node's detail. */
export function NodeCharts({ cluster, name }: { cluster: string; name: string }) {
  if (!useClusterUsable(cluster)) return <p className="text-muted-foreground">Not connected: charts show once the cluster is connected.</p>
  return (
    <div className="grid gap-2">
      <RangePicker kind="node" />
      <Panels kind="node" panels={ALL} query={{ cluster, target: 'node', namespace: '', name }} />
    </div>
  )
}
