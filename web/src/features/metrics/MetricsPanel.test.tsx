import { act, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useAppSettings } from '@/features/settings/appSettings'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { MetricsQuery, MetricsSeries } from '@/transport/types'
import { plots } from '@/test/uplotMock'
import { initialChartState, useCharts } from './chartStore'
import { NodeCharts } from './MetricsCharts'
import { MetricsPanel } from './MetricsPanel'
import { RangePicker } from './RangePicker'

vi.mock('uplot', () => import('@/test/uplotMock'))

const QUERY = { cluster: 'c1', target: 'pod', namespace: 'team-a', name: 'web-0', panel: 'cpu' } as const

const SERIES: MetricsSeries = {
  unit: 'cores',
  truncated: false,
  series: [{ labels: { container: 'app' }, points: [0.1, null, 0.3, null].map((v, i) => ({ t: i * 15_000, v })) }],
}

const panel = (
  <>
    <RangePicker kind="pod" />
    <MetricsPanel kind="pod" title="CPU" query={QUERY} />
  </>
)
const chart = () => screen.getByRole('group', { name: 'CPU chart' })
const queries = (calls: unknown[][]) => calls.filter((c) => c[0] === 'QueryMetrics').map((c) => (c[1] as MetricsQuery).range)
const wait = (ms: number) => act(() => new Promise((r) => setTimeout(r, ms)))

describe('MetricsPanel', () => {
  const poll = useAppSettings.getState().metricsPollSeconds
  beforeEach(() => {
    plots.length = 0
    useCharts.setState(initialChartState())
  })
  afterEach(() => useAppSettings.setState({ metricsPollSeconds: poll }))

  it('draws the last hour with gaps kept as gaps', async () => {
    const { t } = await renderWithSpar(panel, { QueryMetrics: async () => SERIES })
    await wait(0)
    expect(t.calls.filter((c) => c[0] === 'QueryMetrics')).toEqual([['QueryMetrics', { ...QUERY, range: '1h' }]])
    expect(plots).toHaveLength(1)
    expect(plots[0].data).toEqual([[0, 15, 30, 45], [0.1, null, 0.3, null]])
    expect(plots[0].opts.series.slice(1)).toMatchObject([{ label: 'app', spanGaps: false }])
  })

  it('says there is no data for zero series', async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => ({ ...SERIES, series: [] }) })
    expect(await within(chart()).findByText('No data')).toBeInTheDocument()
    expect(plots).toHaveLength(0)
  })

  it("shows the source's problem when there is no source", async () => {
    await renderWithSpar(panel, {
      QueryMetrics: async () => {
        throw new SparError('not_found', 'No Prometheus found')
      },
    })
    expect(await within(chart()).findByText('No Prometheus found')).toBeInTheDocument()
  })

  it('notes a truncated result', async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => ({ ...SERIES, truncated: true }) })
    expect(await within(chart()).findByText(/Truncated/)).toBeInTheDocument()
  })

  it("says when a node chart is the sum of the node's containers", async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => ({ ...SERIES, basis: 'containers' as const }) })
    expect(
      await within(chart()).findByText("Sum of the containers on this node (the node's own cgroup is not collected)"),
    ).toBeInTheDocument()
  })

  it("has no caption for the node's own cgroup", async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => ({ ...SERIES, basis: 'node' as const }) })
    await wait(0)
    expect(within(chart()).queryByText(/Sum of the containers/)).toBeNull()
  })

  it('shows the note in place of a chart, not "No data"', async () => {
    const note = "Node network needs the node's own cgroup series, which this Prometheus does not collect."
    await renderWithSpar(panel, {
      QueryMetrics: async () => ({ ...SERIES, series: [], basis: 'containers' as const, note }),
    })
    expect(await within(chart()).findByText(note)).toBeInTheDocument()
    expect(within(chart()).queryByText('No data')).toBeNull()
    expect(within(chart()).queryByText(/Sum of the containers/)).toBeNull()
    expect(plots).toHaveLength(0)
  })

  it('marks a sample with gaps on both sides, which no line would show', async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => SERIES })
    await wait(0)
    const filter = plots[0].opts.series[1].points?.filter as unknown as (u: unknown, i: number) => number[] | null
    expect(filter?.({ data: plots[0].data }, 1)).toEqual([0, 2])
  })

  it('updates the chart on a new poll, redraws it on a theme change and destroys it on unmount', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    let value = 0
    const { unmount } = await renderWithSpar(panel, {
      QueryMetrics: async () => {
        value++
        return { ...SERIES, series: [{ labels: {}, points: [{ t: 0, v: value }] }] }
      },
    })
    await wait(0)
    const drawn = () => (plots[0].data as number[][])[1][0]
    const first = drawn()
    await wait(80)
    expect(plots).toHaveLength(1)
    expect(drawn()).toBeGreaterThan(first)

    await act(async () => {
      document.documentElement.classList.add('dark')
      await new Promise((r) => setTimeout(r, 10))
    })
    expect(plots.map((p) => p.destroyed)).toEqual([true, false])
    unmount()
    expect(plots[1].destroyed).toBe(true)
    document.documentElement.classList.remove('dark')
  })

  it('keeps the last chart and shows the error when a later poll fails', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    let calls = 0
    await renderWithSpar(panel, {
      QueryMetrics: async () => {
        if (calls++) throw new SparError('forbidden', 'Prometheus rejected the credentials')
        return SERIES
      },
    })
    await wait(80)
    expect(within(chart()).getByText('Prometheus rejected the credentials')).toBeInTheDocument()
    expect(plots).toHaveLength(1)
    expect(plots[0].destroyed).toBe(false)
  })

  it("charts a node over the node range, not the pod's", async () => {
    useCharts.setState({ range: { pod: '7d', node: '6h' } })
    const { t } = await renderWithSpar(<NodeCharts cluster="c1" name="n1" />, { QueryMetrics: async () => SERIES })
    await wait(0)
    expect(queries(t.calls)).toEqual(['6h', '6h', '6h', '6h'])
  })

  it('starts the y axis at zero and labels it in the unit', async () => {
    await renderWithSpar(panel, { QueryMetrics: async () => ({ ...SERIES, unit: 'bytes' }) })
    await wait(0)
    const { scales, axes } = plots[0].opts
    const range = scales?.y.range as unknown as (u: unknown, min: number, max: number) => [number, number]
    expect(range(null, 50, 100)).toEqual([0, expect.closeTo(110)])
    expect(range(null, 0, 0)).toEqual([0, 1])
    const labels = axes?.[1].values as unknown as (u: unknown, ticks: number[]) => string[]
    expect(labels(null, [0, 2 ** 20, 1.5 * 2 ** 30])).toEqual(['0', '1Mi', '1.5Gi'])
  })

  it('refreshes the last hour every poll interval, longer ranges only when asked', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    const { t } = await renderWithSpar(panel, { QueryMetrics: async () => SERIES })
    await wait(100)
    expect(queries(t.calls).length).toBeGreaterThan(2)

    await userEvent.click(screen.getByRole('button', { name: '6h' }))
    expect(screen.getByRole('button', { name: '6h' })).toHaveAttribute('aria-pressed', 'true')
    await wait(10)
    const before = queries(t.calls).filter((r) => r === '6h').length
    expect(before).toBe(1)
    await wait(80)
    expect(queries(t.calls).filter((r) => r === '6h')).toHaveLength(1)

    await userEvent.click(screen.getByRole('button', { name: 'Refresh charts' }))
    await wait(10)
    expect(queries(t.calls).filter((r) => r === '6h')).toHaveLength(2)
  })

  it('keeps one range per detail type', async () => {
    await renderWithSpar(
      <>
        {panel}
        <RangePicker kind="node" />
        <MetricsPanel kind="node" title="Node CPU" query={{ cluster: 'c1', target: 'node', namespace: '', name: 'n1', panel: 'cpu' }} />
      </>,
      { QueryMetrics: async () => SERIES },
    )
    await userEvent.click(screen.getAllByRole('button', { name: '7d' })[0])
    expect(useCharts.getState().range).toEqual({ pod: '7d', node: '1h' })
  })

  it('asks nothing of a cluster that is not connected', async () => {
    const { t } = await renderWithSpar(panel, {
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      QueryMetrics: async () => SERIES,
    })
    await wait(20)
    expect(queries(t.calls)).toEqual([])
    expect(t.calls.filter((c) => c[0] === 'ConnectCluster')).toEqual([])
  })
})
