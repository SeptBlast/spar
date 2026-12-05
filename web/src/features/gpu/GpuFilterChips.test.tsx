import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { usePanes } from '@/state/panes'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { fakeLayout, renderWithSpar } from '@/test/spar'
import type { Accelerator, ColumnHeader, Row } from '@/transport/types'
import { filterByGpu } from './gpuFilter'
import { GpuFilterChips } from './GpuFilterChips'

const NODES = { group: '', version: 'v1', resource: 'nodes' }
const cols: ColumnHeader[] = [
  { name: 'Name', type: 'string' },
  { name: 'Status', type: 'string' },
  { name: 'Accelerator', type: 'string' },
  { name: 'GPUs', type: 'string' },
]

const accel = (family: string, product: string, n: number): Accelerator => ({
  vendor: 'nvidia',
  family,
  product,
  memoryMiB: 0,
  mig: false,
  resource: 'nvidia.com/gpu',
  count: n,
  allocatable: n,
})

const node = (name: string, a?: Accelerator, gpus = ''): Row => ({
  key: `c1/${name}`,
  uid: name,
  cluster: 'c1',
  namespace: '',
  name,
  resourceVersion: '1',
  cells: ['Ready', a ? `${a.product} · ${a.family}` : '', gpus],
  status: 'ok',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
  ...(a ? { accelerator: a } : {}),
})

const rows = [
  node('cpu-1'),
  node('l40s-1', accel('Ada Lovelace', 'L40S', 4), '4/4'),
  node('l40s-2', accel('Ada Lovelace', 'L40S', 4), '2/4'),
  node('h100-1', accel('Hopper', 'H100 80GB', 8), '8/8'),
]

describe('GpuFilterChips', () => {
  it('GpuFilterChips shows one chip per family and filters rows', async () => {
    const onChange = vi.fn()
    render(<GpuFilterChips rows={rows} value="" onChange={onChange} />)
    const chips = screen.getAllByRole('button').map((b) => b.getAttribute('data-chip'))
    expect(chips).toEqual(['all', 'gpu', 'family:Ada Lovelace', 'family:Hopper'])
    expect(screen.getByRole('button', { name: /All nodes/ })).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByRole('button', { name: /GPU nodes/ })).toHaveTextContent('3')
    expect(screen.getByRole('button', { name: /Ada Lovelace/ })).toHaveTextContent('2')
    await userEvent.click(screen.getByRole('button', { name: /Hopper/ }))
    expect(onChange).toHaveBeenCalledWith('family:Hopper')

    expect(filterByGpu(rows, '').map((r) => r.name)).toEqual(['cpu-1', 'l40s-1', 'l40s-2', 'h100-1'])
    expect(filterByGpu(rows, 'gpu').map((r) => r.name)).toEqual(['l40s-1', 'l40s-2', 'h100-1'])
    expect(filterByGpu(rows, 'family:Ada Lovelace').map((r) => r.name)).toEqual(['l40s-1', 'l40s-2'])
    expect(filterByGpu(rows, 'family:Volta')).toEqual([])
  })

  it('keeps the active family chip when no row has it any more, so it can be cleared', () => {
    render(<GpuFilterChips rows={rows} value="family:Volta" onChange={() => {}} />)
    expect(screen.getByRole('button', { name: /Volta/ })).toHaveAttribute('aria-pressed', 'true')
  })

  it('renders nothing when no node has an accelerator', () => {
    const { container } = render(<GpuFilterChips rows={[node('cpu-1')]} value="" onChange={() => {}} />)
    expect(container).toBeEmptyDOMElement()
  })
})

describe('node table GPU display', () => {
  fakeLayout()
  const state = applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 's', columns: cols, rows })

  it('filters node rows from the pane gpuFilter, shows the icon before the name, and resets on cluster change', async () => {
    await renderWithSpar(<ResourceTable paneId="pane-1" state={state} onSelect={() => {}} />)
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODES }))
    expect(screen.getAllByTestId('resource-row')).toHaveLength(4)
    const l40s = screen.getAllByTestId('resource-row').find((r) => r.textContent?.includes('l40s-1'))!
    expect(within(l40s).getByRole('img', { name: 'L40S (Ada Lovelace) accelerator' })).toBeInTheDocument()
    const cpu = screen.getAllByTestId('resource-row').find((r) => r.textContent?.includes('cpu-1'))!
    expect(within(cpu).queryByRole('img')).toBeNull()
    expect(screen.getByRole('columnheader', { name: /Accelerator/ })).toBeInTheDocument()
    expect(screen.getByRole('columnheader', { name: /GPUs/ })).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: /Ada Lovelace/ }))
    expect(usePanes.getState().panes[0].gpuFilter).toBe('family:Ada Lovelace')
    expect(screen.getAllByTestId('resource-row').map((r) => r.querySelector('td:nth-child(2)')?.textContent)).toEqual([
      expect.stringContaining('l40s-1'),
      expect.stringContaining('l40s-2'),
    ])
    expect(screen.getByText('2 items')).toBeInTheDocument()

    act(() => usePanes.getState().update('pane-1', { cluster: 'c2' }))
    expect(usePanes.getState().panes[0].gpuFilter).toBeUndefined()
  })

  it('has no GPU chips on non-node tables', async () => {
    await renderWithSpar(<ResourceTable paneId="pane-1" state={state} onSelect={() => {}} />)
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'configmaps' } }))
    expect(screen.queryByRole('group', { name: 'GPU filter' })).toBeNull()
  })
})
