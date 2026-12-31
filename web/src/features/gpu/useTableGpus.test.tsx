import { act, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { useAppSettings } from '@/features/settings/appSettings'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { initialPanesState, usePanes } from '@/state/panes'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { GPUMetricsResult, GPUStat, Row } from '@/transport/types'
import { useTableGpus } from './useTableGpus'

const node = (name: string, over: Partial<Row> = {}): Row => ({
  key: `c1/${name}`, uid: name, cluster: 'c1', namespace: '', name, resourceVersion: '1', cells: [], status: 'ok',
  createdAt: '2026-10-20T00:00:00Z', labels: {}, ...over,
})
const accelerator = (resource: string) => ({
  vendor: 'v', family: 'f', product: 'p', memoryMiB: 0, mig: false, resource, count: 1, allocatable: 1,
})
const rowsOf = (...rows: Row[]) =>
  applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 's', columns: [{ name: 'Name', type: 'string' }], rows })
const GPU_ROWS = rowsOf(node('n1', { accelerator: accelerator('nvidia.com/gpu') }), node('n2'))
const stat = (over: Partial<GPUStat>): GPUStat => ({
  node: 'n1', index: '0', uuid: 'GPU-0', model: 'H100', util: 0, fbUsedMiB: null, fbFreeMiB: null, tempC: null,
  powerW: null, lastXid: null, xids24h: null, ...over,
})

function Table({ state }: { state: typeof GPU_ROWS }) {
  const gpus = useTableGpus('pane-1', state)
  return <ResourceTable paneId="pane-1" state={state} onSelect={() => {}} gpus={gpus} />
}

async function show(res: () => GPUMetricsResult, gvr = 'nodes', state = GPU_ROWS) {
  usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: { group: '', version: 'v1', resource: gvr } })
  const r = await renderWithSpar(<Table state={state} />, { GPUMetrics: async () => res() })
  await act(async () => {
    usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: { group: '', version: 'v1', resource: gvr } })
    await new Promise((done) => setTimeout(done, 10))
  })
  return r
}
const header = () => screen.queryByRole('columnheader', { name: /GPU Util/ })
const column = () => {
  const at = screen.getAllByRole('columnheader').indexOf(header()!)
  return screen.getAllByTestId('resource-row').map((r) => within(r).getAllByRole('cell')[at].textContent)
}

fakeLayout()

describe('GPU Util column', () => {
  const poll = useAppSettings.getState().metricsPollSeconds
  beforeEach(() => usePanes.setState(initialPanesState()))
  afterEach(() => useAppSettings.setState({ metricsPollSeconds: poll }))

  it("shows each node's mean over its GPUs, and — for a node without", async () => {
    await show(() => ({
      dcgm: true,
      podMapping: true,
      gpus: [
        stat({ util: 20 }),
        // One GPU shared by two pods counts once.
        stat({ util: 20, pod: 'b' }),
        stat({ index: '1', uuid: 'GPU-1', util: 90 }),
        stat({ index: '2', uuid: 'GPU-2', util: null }),
      ],
    }))
    expect(column()).toEqual(['55%', '—'])
  })

  it('is hidden without DCGM', async () => {
    await show(() => ({ dcgm: false, podMapping: false, gpus: [] }))
    expect(header()).toBeNull()
  })

  it('is hidden without Prometheus, with no notice', async () => {
    await show(() => {
      throw new SparError('not_found', 'No Prometheus found')
    })
    expect(header()).toBeNull()
    expect(screen.queryByTestId('gpu-notice')).toBeNull()
  })

  it("shows the source's credential problem", async () => {
    await show(() => {
      throw new SparError('forbidden', 'Prometheus rejected the credentials')
    })
    expect(screen.getByTestId('gpu-notice')).toHaveTextContent('GPU Util unavailable: Prometheus rejected the credentials')
  })

  it.each([
    ['CPU nodes only', rowsOf(node('n1'), node('n2'))],
    ['AMD GPUs only', rowsOf(node('n1', { accelerator: accelerator('amd.com/gpu') }))],
  ])('asks nothing of a cluster with %s', async (_, rows) => {
    const { t } = await show(() => {
      throw new SparError('forbidden', 'services/proxy is forbidden')
    }, 'nodes', rows)
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toEqual([])
    expect(screen.queryByTestId('gpu-notice')).toBeNull()
  })

  it('asks for a time-sliced node, which only its labels show', async () => {
    const rows = rowsOf(node('n1', { labels: { 'nvidia.com/gpu.present': 'true' } }))
    const { t } = await show(() => ({ dcgm: true, podMapping: true, gpus: [] }), 'nodes', rows)
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toHaveLength(1)
  })

  const OK: GPUMetricsResult = { dcgm: true, podMapping: true, gpus: [stat({ util: 40 })] }

  it('keeps the column through an unreachable Prometheus and reads again', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    let calls = 0
    const { t } = await show(() => {
      if (++calls === 2) throw new SparError('unreachable', 'Prometheus timed out')
      return OK
    })
    await act(() => new Promise((done) => setTimeout(done, 100)))
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics').length).toBeGreaterThan(2)
    expect(column()).toEqual(['40%', '—'])
    expect(screen.queryByTestId('gpu-notice')).toBeNull()
  })

  it('shows the last values with the problem while it lasts', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    let calls = 0
    await show(() => {
      if (++calls > 1) throw new SparError('unreachable', 'Prometheus timed out')
      return OK
    })
    await act(() => new Promise((done) => setTimeout(done, 80)))
    expect(column()).toEqual(['40%', '—'])
    expect(screen.getByTestId('gpu-notice')).toHaveTextContent('GPU Util not updated: Prometheus timed out')
  })

  it('drops the old values of a cluster that leaves the table', async () => {
    let fail = false
    const { clusters, t } = await show(() => {
      if (fail) throw new SparError('unreachable', 'Prometheus timed out')
      return OK
    })
    const state = async (state: 'disconnected' | 'ready') => {
      await act(async () => {
        t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { state }) })
        if (state === 'ready') await clusters.getState().activate('c1')
        await new Promise((done) => setTimeout(done, 10))
      })
    }
    expect(column()).toEqual(['40%', '—'])
    fail = true
    await state('disconnected')
    await state('ready')
    expect(header()).toBeNull()
    expect(screen.getByTestId('gpu-notice')).toHaveTextContent('GPU Util unavailable: Prometheus timed out')
  })

  it('drops the old values when the metrics source changes', async () => {
    let fail = false
    const { t } = await show(() => {
      if (fail) throw new SparError('unreachable', 'Prometheus timed out')
      return OK
    })
    expect(column()).toEqual(['40%', '—'])
    fail = true
    await act(async () => {
      const tags = { production: false, readOnly: false, metrics: { mode: 'url' as const, url: 'https://other.example' } }
      t.emit({ type: 'cluster-state', cluster: clusterInfo('c1', { tags }) })
      await new Promise((done) => setTimeout(done, 10))
    })
    expect(header()).toBeNull()
  })

  it('stops asking a cluster whose credential has expired', async () => {
    useAppSettings.setState({ metricsPollSeconds: 0.02 })
    const { t } = await show(() => {
      throw new SparError('auth_expired', 'token expired')
    })
    await act(() => new Promise((done) => setTimeout(done, 80)))
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toHaveLength(1)
  })

  it('reads nothing for another table', async () => {
    const { t } = await show(() => ({ dcgm: true, podMapping: true, gpus: [] }), 'pods')
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toEqual([])
  })
})
