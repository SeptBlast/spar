import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import type { ResourceLine, ResourceSummary } from '@/transport/types'
import { ResourcesCard } from './ResourcesCard'

const line = (name: string, capacity: string, allocatable: string, requested: string, limits: string, f: number): ResourceLine => ({
  name,
  capacity,
  allocatable,
  requested,
  limits,
  requestedFraction: f,
})

const l40s: ResourceSummary = {
  lines: [
    line('cpu', '64', '63800m', '15950m', '40', 0.25),
    line('memory', '1056375788Ki', '1056273388Ki', '64Gi', '128Gi', 0.06),
    line('ephemeral-storage', '1797394236Ki', '1656467509108', '0', '0', 0),
    line('pods', '110', '110', '23', '', 0.21),
    line('nvidia.com/gpu', '4', '4', '4', '4', 1),
  ],
  accelerator: {
    vendor: 'nvidia',
    family: 'Ada Lovelace',
    product: 'NVIDIA-L40S',
    memoryMiB: 46068,
    mig: false,
    resource: 'nvidia.com/gpu',
    count: 4,
    allocatable: 4,
  },
}

const mig: ResourceSummary = {
  lines: [
    line('cpu', '8', '8', '1', '2', 0.125),
    line('memory', '64Gi', '64Gi', '8Gi', '8Gi', 0.125),
    line('ephemeral-storage', '100Gi', '100Gi', '0', '0', 0),
    line('pods', '110', '110', '5', '', 0.05),
    line('nvidia.com/mig-1g.10gb', '14', '14', '10', '10', 10 / 14),
    line('nvidia.com/mig-3g.40gb', '4', '4', '0', '0', 0),
  ],
}

const names = () => screen.getAllByTestId('resource-line').map((r) => within(r).getAllByRole('cell')[0].textContent)

describe('ResourcesCard', () => {
  it('ResourcesCard lists GPU after ephemeral storage and shows MIG profiles', () => {
    const { unmount } = render(<ResourcesCard summary={l40s} />)
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual([
      'Resource',
      'Capacity',
      'Allocatable',
      'Requested',
      'Limits',
      'Requested %',
    ])
    expect(names()).toEqual(['CPU', 'Memory', 'Ephemeral storage', 'Pods', 'GPU (nvidia.com/gpu)'])
    const gpu = screen.getAllByTestId('resource-line')[4]
    expect(within(gpu).getAllByRole('cell').map((c) => c.textContent).slice(1, 5)).toEqual(['4', '4', '4', '4'])
    const cpu = screen.getAllByTestId('resource-line')[0]
    expect(within(cpu).getAllByRole('cell').map((c) => c.textContent).slice(1, 5)).toEqual(['64', '63.8', '15.95', '40'])
    const mem = screen.getAllByTestId('resource-line')[1]
    expect(within(mem).getAllByRole('cell')[1].textContent).toBe('1007.4Gi')
    expect(within(mem).getAllByRole('cell')[3].textContent).toBe('64Gi')
    // Pods have no limits.
    expect(within(screen.getAllByTestId('resource-line')[3]).getAllByRole('cell')[4].textContent).toBe('—')
    unmount()

    render(<ResourcesCard summary={mig} />)
    expect(names()).toEqual([
      'CPU',
      'Memory',
      'Ephemeral storage',
      'Pods',
      'MIG 1g.10gb (nvidia.com/mig-1g.10gb)slices',
      'MIG 3g.40gb (nvidia.com/mig-3g.40gb)slices',
    ])
  })

  it('draws a usage bar from requestedFraction: green under 70%, amber 70-90%, red above 90%', () => {
    render(<ResourcesCard summary={l40s} />)
    const bar = (name: string) => screen.getByRole('progressbar', { name: `${name} requested` })
    expect(bar('CPU')).toHaveAttribute('aria-valuenow', '25')
    expect(bar('CPU')).toHaveAttribute('data-level', 'ok')
    expect(bar('GPU (nvidia.com/gpu)')).toHaveAttribute('aria-valuenow', '100')
    expect(bar('GPU (nvidia.com/gpu)')).toHaveAttribute('data-level', 'high')
    expect(bar('Ephemeral storage')).toHaveAttribute('aria-valuenow', '0')
  })

  it('shows an empty state with no lines', () => {
    render(<ResourcesCard summary={{ lines: null }} />)
    expect(screen.getByText('No resources reported.')).toBeInTheDocument()
  })

  it('pod mode renders the server lines: Requested and Limits only, "—" for an unbounded limit', () => {
    const summary: ResourceSummary = {
      lines: [
        line('cpu', '', '', '3', '', 0),
        line('memory', '', '', '1536Mi', '2Gi', 0),
        line('ephemeral-storage', '', '', '', '', 0),
        line('nvidia.com/gpu', '', '', '2', '2', 0),
        { ...line('nvidia.com/mig-1g.10gb', '', '', '2', '2', 0), unit: 'slices' },
      ],
    }
    summary.lines![0].limitUnbounded = true
    summary.lines![2].limitUnbounded = true
    render(<ResourcesCard summary={summary} mode="pod" />)
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent)).toEqual(['Resource', 'Requested', 'Limits'])
    const cells = (i: number) => within(screen.getAllByTestId('resource-line')[i]).getAllByRole('cell').map((c) => c.textContent)
    expect(cells(0)).toEqual(['CPU', '3', '—'])
    expect(screen.getAllByTestId('resource-line')[0].querySelectorAll('td')[2]).toHaveAttribute('title', 'Unbounded: a container sets no limit')
    expect(cells(1)).toEqual(['Memory', '1.5Gi', '2Gi'])
    expect(cells(2)).toEqual(['Ephemeral storage', '—', '—'])
    expect(cells(3)).toEqual(['GPU (nvidia.com/gpu)', '2', '2'])
    expect(cells(4)).toEqual(['MIG 1g.10gb (nvidia.com/mig-1g.10gb)slices', '2', '2'])
    expect(screen.queryByRole('progressbar')).toBeNull()
  })

  const used = () => screen.getByRole('progressbar', { name: 'CPU used' })
  const withUsage = (requested: string, limits: string, allocatable = ''): ResourceSummary => ({
    lines: [{ ...line('cpu', allocatable, allocatable, requested, limits, 0), usage: '500m' }],
  })

  it('a node usage bar is usage over allocatable, beside the requested one', () => {
    render(<ResourcesCard summary={withUsage('1', '1', '2')} />)
    expect(screen.getAllByRole('columnheader').map((h) => h.textContent).slice(-2)).toEqual(['Requested %', 'Used'])
    expect(used()).toHaveAttribute('aria-valuenow', '25')
    expect(screen.getByText('500m')).toBeInTheDocument()
  })

  it('a pod usage bar is usage over limit, else over request', () => {
    const { unmount } = render(<ResourcesCard summary={withUsage('2', '1')} mode="pod" />)
    expect(used()).toHaveAttribute('aria-valuenow', '50')
    unmount()
    render(<ResourcesCard summary={withUsage('2', '0')} mode="pod" />)
    expect(used()).toHaveAttribute('aria-valuenow', '25')
  })

  it('shows the usage without a bar when limit and request are both 0', () => {
    render(<ResourcesCard summary={withUsage('0', '')} mode="pod" />)
    expect(screen.getByText('500m')).toBeInTheDocument()
    expect(screen.queryByRole('progressbar')).toBeNull()
  })

  it('labels usage above its bound with the real share and a full bar', () => {
    render(<ResourcesCard summary={{ lines: [{ ...line('cpu', '', '', '600m', '', 0), usage: '672m' }] }} mode="pod" />)
    expect(screen.getByText('112%')).toBeInTheDocument()
    expect(used()).toHaveAttribute('aria-valuetext', '112%')
    expect(used()).toHaveAttribute('aria-valuenow', '100')
    expect(used().firstElementChild).toHaveStyle({ width: '100%' })
  })
})
