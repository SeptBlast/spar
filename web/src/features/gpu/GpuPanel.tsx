import type { ReactNode } from 'react'
import { MetricsPanel } from '@/features/metrics/MetricsPanel'
import type { GPUMetricsResult, GPUStat, MetricsQuery } from '@/transport/types'
import type { SparError } from '@/transport/transport'
import { GpuTable } from './GpuTable'
import { useGpuMetrics } from './useGpuMetrics'

const TITLES = {
  'gpu-util': 'GPU utilisation',
  'gpu-fb': 'GPU framebuffer',
  'gpu-temp': 'GPU temperature',
  'gpu-power': 'GPU power',
} as const

const muted = (text: string) => <p className="text-muted-foreground">{text}</p>

/**
 * The GPUs of one result, or why there are none. Its charts show wherever there
 * is DCGM: the range may have data when there is no GPU now.
 */
function Gpus({
  data,
  error,
  gpus,
  none,
  children,
}: {
  data: GPUMetricsResult | null
  error: SparError | null
  gpus: GPUStat[]
  none: string
  children: ReactNode
}) {
  return (
    <div className="grid gap-2">
      {error && (
        <p className="text-status-warn">
          {error.code === 'not_found' ? `GPU metrics need Prometheus: ${error.message}` : error.message}
        </p>
      )}
      {!data ? (
        !error && muted('Loading…')
      ) : !data.dcgm ? (
        muted("No DCGM exporter metrics in this cluster's Prometheus.")
      ) : (
        <>
          {gpus.length === 0 ? muted(none) : <GpuTable gpus={gpus} />}
          {children}
        </>
      )}
    </div>
  )
}

function charts(
  kind: 'pod' | 'node',
  panels: (keyof typeof TITLES)[],
  query: Omit<MetricsQuery, 'range' | 'panel'>,
) {
  return panels.map((panel) => <MetricsPanel key={panel} kind={kind} title={TITLES[panel]} query={{ ...query, panel }} />)
}

/** A node's per-GPU table and charts; the charts follow the node's range picker. */
export function NodeGpus({ cluster, name }: { cluster: string; name: string }) {
  const { usable, data, error } = useGpuMetrics('node', cluster, name)
  if (!usable) return muted('Not connected: GPUs show once the cluster is connected.')
  return (
    <Gpus
      data={data}
      error={error}
      gpus={data?.gpus ?? []}
      none="The DCGM exporter reports no GPU for this node (its series must name the node)."
    >
      {charts('node', ['gpu-util', 'gpu-fb', 'gpu-temp', 'gpu-power'], { cluster, target: 'node', namespace: '', name })}
    </Gpus>
  )
}

/** The GPUs assigned to a pod, with their utilisation and framebuffer. */
export function PodGpus({
  cluster,
  namespace,
  name,
  running,
}: {
  cluster: string
  namespace: string
  name: string
  /** Only a running pod is sure to hold its GPUs. */
  running: boolean
}) {
  // The whole cluster: the pod's series need not say which node they are from.
  const { usable, data, error } = useGpuMetrics('pod', cluster, '')
  if (!usable) return null
  const mine = (data?.gpus ?? []).filter((g) => g.namespace === namespace && g.pod === name)
  return (
    <Gpus
      data={data}
      error={error}
      gpus={mine}
      none={
        running && data && !data.podMapping
          ? 'GPU-to-pod mapping is not enabled in the DCGM exporter'
          : 'The DCGM exporter reports no GPU for this pod.'
      }
    >
      {charts('pod', ['gpu-util', 'gpu-fb'], { cluster, target: 'pod', namespace, name })}
    </Gpus>
  )
}
