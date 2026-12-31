import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { initialChartState, useCharts } from '@/features/metrics/chartStore'
import { RangePicker } from '@/features/metrics/RangePicker'
import { useAppSettings } from '@/features/settings/appSettings'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { GPUMetricsResult, GPUStat, MetricsQuery, MetricsSeries } from '@/transport/types'
import { NodeGpus, PodGpus } from './GpuPanel'

vi.mock('uplot', () => import('@/test/uplotMock'))

const stat = (over: Partial<GPUStat> = {}): GPUStat => ({
  node: 'n1', index: '0', uuid: 'GPU-0', model: 'H100', util: 50, fbUsedMiB: 1, fbFreeMiB: 1,
  tempC: 40, powerW: 100, lastXid: 0, xids24h: 0, namespace: 'ml', pod: 'train-0', ...over,
})
const result = (over: Partial<GPUMetricsResult> = {}): GPUMetricsResult => ({ gpus: [stat()], podMapping: true, dcgm: true, ...over })
const SERIES: MetricsSeries = { unit: 'percent', truncated: false, series: [] }

const node = <NodeGpus cluster="c1" name="n1" />
const pod = <PodGpus cluster="c1" namespace="ml" name="train-0" running />
const wait = (ms: number) => act(() => new Promise((r) => setTimeout(r, ms)))
const panels = (calls: unknown[][]) => calls.filter((c) => c[0] === 'QueryMetrics').map((c) => (c[1] as MetricsQuery).panel)

async function show(ui: typeof node, res: GPUMetricsResult | SparError) {
  const r = await renderWithSpar(ui, {
    GPUMetrics: async () => {
      if (res instanceof SparError) throw res
      return res
    },
    QueryMetrics: async () => SERIES,
  })
  await wait(0)
  return r
}

describe('GPU panels', () => {
  const poll = useAppSettings.getState().metricsPollSeconds
  beforeEach(() => useCharts.setState(initialChartState()))
  afterEach(() => useAppSettings.setState({ metricsPollSeconds: poll }))

  it("lists a node's GPUs and charts them", async () => {
    const { t } = await show(node, result())
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toEqual([['GPUMetrics', 'c1', 'n1']])
    expect(screen.getByRole('cell', { name: 'ml/train-0' })).toBeInTheDocument()
    expect(panels(t.calls)).toEqual(['gpu-util', 'gpu-fb', 'gpu-temp', 'gpu-power'])
  })

  // An exporter that has stopped, or a pod that has finished, still has history.
  it.each([
    ['node', node, /reports no GPU for this node/, 4],
    ['pod', pod, 'The DCGM exporter reports no GPU for this pod.', 2],
  ])('charts a %s that has no GPU now', async (_, ui, text, charts) => {
    const { t } = await show(ui, result({ gpus: [] }))
    expect(screen.getByText(text)).toBeInTheDocument()
    expect(panels(t.calls)).toHaveLength(charts)
  })

  it("shows only the pod's GPUs, with utilisation and framebuffer charts", async () => {
    const { t } = await show(pod, result({ gpus: [stat(), stat({ index: '1', uuid: 'GPU-1', pod: 'other' })] }))
    // A pod's GPUs are asked of the whole cluster: the series may not name their node.
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toEqual([['GPUMetrics', 'c1', '']])
    expect(screen.getAllByRole('row')).toHaveLength(2)
    expect(panels(t.calls)).toEqual(['gpu-util', 'gpu-fb'])
  })

  it('says GPU-to-pod mapping is not enabled', async () => {
    const { t } = await show(pod, result({ gpus: [stat({ namespace: undefined, pod: undefined })], podMapping: false }))
    expect(screen.getByText('GPU-to-pod mapping is not enabled in the DCGM exporter')).toBeInTheDocument()
    expect(panels(t.calls)).toEqual(['gpu-util', 'gpu-fb'])
  })

  it('does not blame the mapping when other pods are mapped', async () => {
    await show(pod, result({ gpus: [stat({ pod: 'other' })] }))
    expect(screen.getByText('The DCGM exporter reports no GPU for this pod.')).toBeInTheDocument()
    expect(screen.queryByText(/mapping is not enabled/)).toBeNull()
  })

  it.each([
    ['node', node],
    ['pod', pod],
  ])('says the %s GPU panel needs Prometheus', async (_, ui) => {
    await show(ui, new SparError('not_found', 'No Prometheus found'))
    expect(screen.getByText('GPU metrics need Prometheus: No Prometheus found')).toBeInTheDocument()
  })

  it("shows the source's credential problem", async () => {
    await show(node, new SparError('forbidden', 'Prometheus rejected the credentials'))
    expect(screen.getByText('Prometheus rejected the credentials')).toBeInTheDocument()
  })

  it('says when there is no DCGM exporter', async () => {
    const { t } = await show(node, result({ gpus: [], dcgm: false }))
    expect(panels(t.calls)).toEqual([])
    expect(screen.getByText("No DCGM exporter metrics in this cluster's Prometheus.")).toBeInTheDocument()
  })

  it('reads again every poll interval and on Refresh', async () => {
    useAppSettings.setState({ metricsPollSeconds: 3600 })
    const { t } = await show(
      <>
        <RangePicker kind="node" />
        {node}
      </>,
      result(),
    )
    const reads = () => t.calls.filter((c) => c[0] === 'GPUMetrics').length
    expect(reads()).toBe(1)
    await userEvent.click(screen.getByRole('button', { name: 'Refresh charts' }))
    await wait(10)
    expect(reads()).toBe(2)
  })

  it('asks nothing of a cluster that is not connected', async () => {
    const { t } = await renderWithSpar(node, {
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      GPUMetrics: async () => result(),
    })
    await wait(10)
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics' || c[0] === 'ConnectCluster')).toEqual([])
  })
})
