import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { applyEvent, EMPTY_ROWS, type RowState } from '@/state/rows'
import { initialPanesState, usePanes } from '@/state/panes'
import { fakeLayout } from '@/test/spar'
import type { ColumnHeader, Row } from '@/transport/types'
import { ResourceTable } from './ResourceTable'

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
  it('PVC table shows Used per mounted claim and sorts by fullness', async () => {
    usePanes.getState().update('pane-1', { gvr: { group: '', version: 'v1', resource: 'persistentvolumeclaims' } })
    const G = 2 ** 30
    render(
      <ResourceTable
        paneId="pane-1"
        state={stateOf([row(1, '0'), row(2, '0'), row(3, '0')])}
        onSelect={() => {}}
        volumes={{
          'default/pod-00001': { usedBytes: 2 * G, capacityBytes: 10 * G, availableBytes: 8 * G },
          'default/pod-00002': { usedBytes: 19 * G, capacityBytes: 20 * G, availableBytes: G },
        }}
      />,
    )
    expect(screen.getByText('2Gi (20%)')).toBeInTheDocument()
    expect(screen.getByText('19Gi (95%)')).toHaveClass('text-usage-high')
    await userEvent.click(screen.getByRole('button', { name: /^Used/ }))
    await userEvent.click(screen.getByRole('button', { name: /^Used/ }))
    expect(firstCellTexts()[0]).toBe('pod-00002')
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
