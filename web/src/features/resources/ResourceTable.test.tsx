import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { applyEvent, EMPTY_ROWS, type RowState } from '@/state/rows'
import { initialPanesState, usePanes } from '@/state/panes'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { ColumnHeader, Row } from '@/transport/types'
import { ResourceTable } from './ResourceTable'
import { useTableMetrics } from './usePodMetrics'

const cols: ColumnHeader[] = [
  { name: 'Name', type: 'string' },
  { name: 'Namespace', type: 'string' },
  { name: 'Restarts', type: 'integer' },
]

function row(i: number, restarts: string, status = 'ok'): Row {
  const name = `pod-${String(i).padStart(5, '0')}`
  return {
    key: `c1/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'default',
    name,
    resourceVersion: '1',
    cells: [restarts],
    status,
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

function stateOf(rows: Row[]): RowState {
  return applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 'sub-1', columns: cols, rows })
}

const bodyRows = () => screen.queryAllByTestId('resource-row')
const firstCellTexts = () => bodyRows().map((r) => within(r).getAllByRole('cell')[1].textContent)

fakeLayout()

beforeEach(() => {
  usePanes.setState(initialPanesState())
  usePanes.getState().update('pane-1', { gvr: { group: '', version: 'v1', resource: 'pods' } })
})

describe('ResourceTable', () => {
  const G = 2 ** 30
  const claimCols: ColumnHeader[] = [
    { name: 'Name', type: 'string' },
    { name: 'Capacity', type: 'string' },
    { name: 'StorageClass', type: 'string' },
  ]
  const claims = () =>
    applyEvent(EMPTY_ROWS, {
      type: 'snapshot',
      subId: 'sub-1',
      columns: claimCols,
      rows: [1, 2, 3, 4].map((i) => ({ ...row(i, ''), cells: ['100Gi', 'gp3'] })),
    })
  const used = (gib: number) => ({ usedBytes: gib * G, capacityBytes: 100 * G, availableBytes: (100 - gib) * G })

  it('the claims table shows Used after Capacity, coloured by fullness, and sorts by it', async () => {
    usePanes.getState().update('pane-1', { gvr: { group: '', version: 'v1', resource: 'persistentvolumeclaims' } })
    render(
      <ResourceTable
        paneId="pane-1"
        state={claims()}
        onSelect={() => {}}
        volumes={{
          usage: {
            'c1/default/pod-00001': used(80),
            'c1/default/pod-00002': used(91),
            'c1/default/pod-00003': used(81),
          },
          problem: { cluster: 'c1', message: '1 of 2 nodes did not report volume usage (n2)' },
        }}
      />,
    )
    const headers = screen.getAllByRole('columnheader').map((h) => h.textContent)
    expect(headers.indexOf('Used')).toBe(headers.indexOf('Capacity') + 1)
    expect(screen.getByText('80Gi (80%)')).not.toHaveClass('text-usage-warn', 'text-usage-high')
    expect(screen.getByText('81Gi (81%)')).toHaveClass('text-usage-warn')
    expect(screen.getByText('91Gi (91%)')).toHaveClass('text-usage-high')
    expect(screen.getByTitle('Not mounted, or usage not reported')).toHaveTextContent('—')
    expect(screen.getByTestId('volumes-notice')).toHaveTextContent('1 of 2 nodes')

    const names = () => firstCellTexts()
    await userEvent.click(screen.getByRole('button', { name: /^Used/ }))
    expect(names()).toEqual(['pod-00004', 'pod-00001', 'pod-00003', 'pod-00002'])
    await userEvent.click(screen.getByRole('button', { name: /^Used/ }))
    expect(names()).toEqual(['pod-00002', 'pod-00003', 'pod-00001', 'pod-00004'])
  })

  it('other tables have no Used column', () => {
    render(<ResourceTable paneId="pane-1" state={claims()} onSelect={() => {}} />)
    expect(screen.queryByRole('columnheader', { name: /^Used/ })).toBeNull()
  })

  const widths = () => usePanes.getState().columnWidths['/pods'] ?? {}

  it('column resize updates pane columnWidths', async () => {
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0')])} onSelect={() => {}} />)
    const handle = screen.getByRole('separator', { name: 'Resize column Restarts' })
    handle.setPointerCapture = () => {}
    fireEvent.pointerDown(handle, { clientX: 100, pointerId: 1 })
    fireEvent.pointerMove(handle, { clientX: 160, pointerId: 1 })
    fireEvent.pointerUp(handle, { pointerId: 1 })
    const dragged = widths().Restarts
    expect(dragged).toBeGreaterThan(0)
    handle.focus()
    await userEvent.keyboard('{ArrowRight}')
    expect(widths().Restarts).toBe(dragged + 16)
    // The grid uses the stored width.
    expect(bodyRows()[0].style.gridTemplateColumns).toContain(`${dragged + 16}px`)
    // Widths belong to the resource type and survive switching away and back.
    act(() => usePanes.getState().update('pane-1', { gvr: { group: 'apps', version: 'v1', resource: 'deployments' } }))
    act(() => usePanes.getState().update('pane-1', { gvr: { group: '', version: 'v1', resource: 'pods' } }))
    expect(widths().Restarts).toBe(dragged + 16)
  })

  it('double-click auto-fits', () => {
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0'), row(2, '12345')])} onSelect={() => {}} />)
    const contentWidths = [40, 50, 120]
    document.querySelectorAll('[data-column="Restarts"]').forEach((el, i) => {
      Object.defineProperty(el.firstElementChild!, 'scrollWidth', { configurable: true, value: contentWidths[i] ?? 0 })
    })
    fireEvent.doubleClick(screen.getByRole('separator', { name: 'Resize column Restarts' }))
    expect(widths().Restarts).toBe(120 + 16)
  })

  it('renders 10,000 rows with fewer than 100 row DOM nodes', () => {
    const rows = Array.from({ length: 10_000 }, (_, i) => row(i, String(i % 7)))
    render(<ResourceTable paneId="pane-1" state={stateOf(rows)} onSelect={() => {}} />)
    const n = bodyRows().length
    expect(n).toBeGreaterThan(0)
    expect(n).toBeLessThan(100)
    expect(document.querySelectorAll('[role="row"]').length).toBeLessThan(100)
  })

  it('header click sorts (integer columns numerically) and toggles direction', async () => {
    const state = stateOf([row(1, '10'), row(2, '9'), row(3, '100')])
    render(<ResourceTable paneId="pane-1" state={state} onSelect={() => {}} />)
    expect(firstCellTexts()).toEqual(['pod-00001', 'pod-00002', 'pod-00003'])

    await userEvent.click(screen.getByRole('button', { name: /Restarts/ }))
    const col = screen.getAllByRole('columnheader').findIndex((h) => /Restarts/.test(h.textContent ?? ''))
    const restarts = () => bodyRows().map((r) => within(r).getAllByRole('cell')[col].textContent)
    expect(restarts()).toEqual(['9', '10', '100'])
    expect(screen.getByRole('columnheader', { name: /Restarts/ })).toHaveAttribute('aria-sort', 'ascending')

    await userEvent.click(screen.getByRole('button', { name: /Restarts/ }))
    expect(restarts()).toEqual(['100', '10', '9'])
    expect(screen.getByRole('columnheader', { name: /Restarts/ })).toHaveAttribute('aria-sort', 'descending')
  })

  it('row click calls onSelect with an ObjectRef', async () => {
    const onSelect = vi.fn()
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0')])} onSelect={onSelect} />)
    await userEvent.click(screen.getByText('pod-00001'))
    expect(onSelect).toHaveBeenCalledWith({
      cluster: 'c1',
      gvr: { group: '', version: 'v1', resource: 'pods' },
      namespace: 'default',
      name: 'pod-00001',
    })
  })

  it('shows a status colour stripe per row', () => {
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0', 'error'), row(2, '0', 'ok')])} onSelect={() => {}} />)
    const [a, b] = bodyRows()
    expect(a).toHaveAttribute('data-status', 'error')
    expect(b).toHaveAttribute('data-status', 'ok')
  })

  it('ticks the Age column every second from one shared clock', () => {
    vi.useFakeTimers({ now: new Date('2026-10-20T00:00:30Z') })
    try {
      const setIntervalSpy = vi.spyOn(globalThis, 'setInterval')
      render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0'), row(2, '0'), row(3, '0')])} onSelect={() => {}} />)
      expect(screen.getAllByText('30s')).toHaveLength(3)
      act(() => vi.advanceTimersByTime(1000))
      expect(screen.getAllByText('31s')).toHaveLength(3)
      expect(setIntervalSpy).toHaveBeenCalledTimes(1)
      setIntervalSpy.mockRestore()
    } finally {
      vi.useRealTimers()
    }
  })

  it('hides a column from the visibility menu', async () => {
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '7')])} onSelect={() => {}} />)
    expect(screen.getByRole('columnheader', { name: /Restarts/ })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Columns' }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Restarts' }))
    expect(screen.queryByRole('columnheader', { name: /Restarts/ })).toBeNull()
  })

  it('selects rows with the checkbox column without selecting the object', async () => {
    const onSelect = vi.fn()
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0'), row(2, '0')])} onSelect={onSelect} />)
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select pod-00001' }))
    expect(screen.getByRole('checkbox', { name: 'Select pod-00001' })).toBeChecked()
    expect(onSelect).not.toHaveBeenCalled()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select all' }))
    expect(screen.getByRole('checkbox', { name: 'Select pod-00002' })).toBeChecked()
  })

  it('shows "Syncing <resource>…" instead of "0 items" while loading', () => {
    render(<ResourceTable paneId="pane-1" state={EMPTY_ROWS} loading onSelect={() => {}} />)
    expect(screen.getAllByText('Syncing pods…').length).toBeGreaterThan(0)
    expect(screen.getByRole('status')).toBeInTheDocument()
    expect(screen.queryByText(/0 items/)).toBeNull()
  })

  it('keeps known column headers while loading', () => {
    const s = { ...EMPTY_ROWS, columns: cols }
    render(<ResourceTable paneId="pane-1" state={s} loading onSelect={() => {}} />)
    expect(screen.getByRole('columnheader', { name: /Restarts/ })).toBeInTheDocument()
  })

  it('stores sort and hidden columns in the pane (controlled state)', async () => {
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '7')])} onSelect={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: /Restarts/ }))
    expect(usePanes.getState().panes[0].sort).toEqual({ column: 'Restarts', desc: false })
    await userEvent.click(screen.getByRole('button', { name: 'Columns' }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Namespace' }))
    expect(usePanes.getState().panes[0].hiddenColumns).toEqual(['Namespace'])
  })

  it('renders sort and hidden columns from the pane', () => {
    usePanes.getState().update('pane-1', { sort: { column: 'Restarts', desc: true }, hiddenColumns: ['Namespace'] })
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '9'), row(2, '100')])} onSelect={() => {}} />)
    expect(screen.queryByRole('columnheader', { name: /Namespace/ })).toBeNull()
    expect(screen.getByRole('columnheader', { name: /Restarts/ })).toHaveAttribute('aria-sort', 'descending')
    expect(firstCellTexts()).toEqual(['pod-00002', 'pod-00001'])
  })
  it('bulk delete passes only selected rows that still exist', async () => {
    const onDeleteSelected = vi.fn()
    const { rerender } = render(
      <ResourceTable paneId="pane-1" state={stateOf([row(1, '0'), row(2, '0'), row(3, '0')])} onSelect={() => {}} onDeleteSelected={onDeleteSelected} />,
    )
    expect(screen.queryByRole('button', { name: /Delete selected/ })).toBeNull()
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select pod-00001' }))
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select pod-00002' }))
    // pod-00002 is removed on the server while still selected.
    rerender(
      <ResourceTable paneId="pane-1" state={stateOf([row(1, '0'), row(3, '0')])} onSelect={() => {}} onDeleteSelected={onDeleteSelected} />,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete selected (1)' }))
    expect(onDeleteSelected).toHaveBeenCalledWith([
      { cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'default', name: 'pod-00001' },
    ])
  })

  it('bulk delete is disabled on a read-only cluster', async () => {
    const onDeleteSelected = vi.fn()
    render(<ResourceTable paneId="pane-1" state={stateOf([row(1, '0')])} onSelect={() => {}} readOnly onDeleteSelected={onDeleteSelected} />)
    await userEvent.click(screen.getByRole('checkbox', { name: 'Select pod-00001' }))
    const b = screen.getByRole('button', { name: 'Delete selected (1)' })
    expect(b).toBeDisabled()
    expect(b.closest('[title]')).toHaveAttribute('title', 'Cluster is read-only')
  })
})

describe('ResourceTable node usage', () => {
  const nodeState = applyEvent(EMPTY_ROWS, {
    type: 'snapshot',
    subId: 'sub-1',
    columns: [{ name: 'Name', type: 'string' }],
    rows: ['n1', 'n2'].map((name) => ({ ...row(0, ''), key: `c1/${name}`, uid: name, name, namespace: '', cells: [] })),
  })
  function NodeTable() {
    return <ResourceTable paneId="pane-1" state={nodeState} onSelect={() => {}} metrics={useTableMetrics('pane-1')} />
  }
  const showNodes = () =>
    act(() => usePanes.getState().update('pane-1', { view: 'resources', cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'nodes' } }))
  const cellsOf = (name: string) =>
    within(screen.getAllByTestId('resource-row').find((r) => r.textContent?.includes(name))!)
      .getAllByRole('cell')
      .map((c) => c.textContent)

  it('renders CPU and Memory from NodeMetrics', async () => {
    const { t } = await renderWithSpar(<NodeTable />, {
      NodeMetrics: async () => ({ n1: { cpu: '1500m', memory: '3Gi' } }),
    })
    showNodes()
    expect(await screen.findByText('1.5')).toBeInTheDocument()
    expect(cellsOf('n1')).toEqual(expect.arrayContaining(['1.5', '3Gi']))
    expect(cellsOf('n2')).not.toContain('1.5')
    expect(t.calls.filter((c) => c[0] === 'NodeMetrics' || c[0] === 'PodMetrics')).toEqual([['NodeMetrics', 'c1']])
  })

  it('shows a one-line notice when metrics-server is not installed', async () => {
    await renderWithSpar(<NodeTable />, {
      NodeMetrics: async () => {
        throw new SparError('not_found', 'metrics-server is not installed')
      },
    })
    showNodes()
    expect(await screen.findByTestId('metrics-notice')).toHaveTextContent(
      'metrics-server is not installed: CPU and Memory are empty',
    )
  })

  it('shows large usage in readable units', async () => {
    await renderWithSpar(<NodeTable />, {
      NodeMetrics: async () => ({ n1: { cpu: '118525m', memory: '1081645Mi' }, n2: { cpu: '675m', memory: '512Mi' } }),
    })
    showNodes()
    await screen.findByText('118.53')
    expect(cellsOf('n1')).toEqual(expect.arrayContaining(['118.53', '1Ti']))
    expect(cellsOf('n2')).toEqual(expect.arrayContaining(['675m', '512Mi']))
  })

  it('sorts CPU and Memory on Nodes by quantity, not as text', async () => {
    await renderWithSpar(<NodeTable />, {
      NodeMetrics: async () => ({ n1: { cpu: '1500m', memory: '900Mi' }, n2: { cpu: '900m', memory: '2Gi' } }),
    })
    showNodes()
    await screen.findByText('1.5')
    const names = () => screen.getAllByTestId('resource-row').map((r) => within(r).getAllByRole('cell')[1].textContent)
    await userEvent.click(screen.getByRole('button', { name: /^CPU/ }))
    // As text '1500m' < '900m'; as quantities 900m is the smaller.
    expect(names()).toEqual(['n2', 'n1'])
    await userEvent.click(screen.getByRole('button', { name: /^CPU/ }))
    expect(names()).toEqual(['n1', 'n2'])
    // As text '2Gi' < '900Mi'.
    await userEvent.click(screen.getByRole('button', { name: /^Memory/ }))
    expect(names()).toEqual(['n1', 'n2'])
  })

  it('keeps same-named nodes of compared clusters apart', async () => {
    const merged = applyEvent(EMPTY_ROWS, {
      type: 'snapshot',
      subId: 'sub-1',
      columns: [{ name: 'Name', type: 'string' }],
      rows: ['c1', 'c2'].map((cluster) => ({ ...row(0, ''), key: `${cluster}/n1`, uid: cluster, cluster, name: 'n1', namespace: '', cells: [] })),
    })
    function Compare() {
      return <ResourceTable paneId="pane-1" state={merged} onSelect={() => {}} metrics={useTableMetrics('pane-1')} />
    }
    await renderWithSpar(<Compare />, {
      ListClusters: async () => [clusterInfo('c1'), clusterInfo('c2')],
      NodeMetrics: async (id) => ({ n1: { cpu: id === 'c1' ? '11m' : '22m', memory: '1Mi' } }),
    })
    showNodes()
    act(() => usePanes.getState().update('pane-1', { compareClusters: ['c1', 'c2'] }))
    expect(await screen.findByText('11m')).toBeInTheDocument()
    expect(await screen.findByText('22m')).toBeInTheDocument()
  })

  it('does not ask again when the namespace filter changes', async () => {
    const { t } = await renderWithSpar(<NodeTable />, { NodeMetrics: async () => ({ n1: { cpu: '1m', memory: '1Mi' } }) })
    showNodes()
    await screen.findByText('1m')
    act(() => usePanes.getState().update('pane-1', { namespaces: ['shop'] }))
    await act(() => new Promise((r) => setTimeout(r, 20)))
    expect(t.calls.filter((c) => c[0] === 'NodeMetrics')).toHaveLength(1)
  })

  it('names node metrics in the forbidden notice', async () => {
    await renderWithSpar(<NodeTable />, {
      NodeMetrics: async () => {
        throw new SparError('forbidden', 'nope')
      },
    })
    showNodes()
    expect(await screen.findByTestId('metrics-notice')).toHaveTextContent('No permission to read node metrics')
  })
})
