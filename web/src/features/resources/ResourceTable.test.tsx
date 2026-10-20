import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vitest'
import { applyEvent, EMPTY_ROWS, type RowState } from '@/state/rows'
import { initialPanesState, usePanes } from '@/state/panes'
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

// jsdom has no layout: give elements a 600px-tall viewport so the
// virtualiser computes a visible range like a real window would.
const sizes = ['clientHeight', 'clientWidth', 'offsetHeight', 'offsetWidth'] as const
const saved = sizes.map((k) => Object.getOwnPropertyDescriptor(HTMLElement.prototype, k))
beforeAll(() => {
  for (const k of sizes) {
    Object.defineProperty(HTMLElement.prototype, k, { configurable: true, get: () => (k.endsWith('Height') ? 600 : 1000) })
  }
})
afterAll(() => {
  sizes.forEach((k, i) => {
    const d = saved[i]
    if (d) Object.defineProperty(HTMLElement.prototype, k, d)
  })
})

beforeEach(() => {
  usePanes.setState(initialPanesState())
  usePanes.getState().update('pane-1', { gvr: { group: '', version: 'v1', resource: 'pods' } })
})

describe('ResourceTable', () => {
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
    const restarts = () => bodyRows().map((r) => within(r).getAllByRole('cell')[3].textContent)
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
})
