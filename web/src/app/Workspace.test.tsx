import { act, fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { usePanes } from '@/state/panes'
import { fakeLayout, renderWithSpar } from '@/test/spar'
import type { MemoryTransport } from '@/transport/memory'
import type { Query, Row } from '@/transport/types'
import { Workspace } from './Workspace'

const PODS = { group: '', version: 'v1', resource: 'pods' }

function nsRow(name: string): Row {
  return {
    key: `c1/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: '',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

const forbidden = (message: string) => JSON.stringify({ code: 'forbidden', message })

/** Subscribe handler: namespaces get `nsResult`, everything else `main`. */
function subscribe(t: () => MemoryTransport, nsResult: 'list' | 'forbidden', main: (q: Query) => Promise<string>) {
  let seq = 0
  return async (q: Query) => {
    if (q.gvr.resource === 'namespaces') {
      if (nsResult === 'forbidden') throw forbidden('namespaces is forbidden')
      const id = `ns-${++seq}`
      t().emit({ type: 'snapshot', subId: id, rows: [nsRow('kube-system'), nsRow('default')] })
      return id
    }
    return main(q)
  }
}

async function showPods() {
  act(() => usePanes.getState().update('pane-1', { gvr: PODS }))
}

const mainQueries = (t: MemoryTransport) =>
  t.calls.filter((c) => c[0] === 'Subscribe' && (c[1] as Query).gvr.resource === 'pods').map((c) => c[1] as Query)

describe('Workspace pane', () => {
  fakeLayout()

  it('renders a forbidden Subscribe inline as "No permission: <message>"', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(
        () => t,
        'list',
        async () => {
          throw forbidden('no cluster-wide access to pods; select a namespace')
        },
      ),
    }))
    await showPods()
    expect(await screen.findByText('No permission: no cluster-wide access to pods; select a namespace')).toBeInTheDocument()
  })

  it('shows an invalid label selector error under the selector input', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(
        () => t,
        'list',
        async (q) => {
          if (q.labelSelector) throw JSON.stringify({ code: 'invalid', message: 'invalid label selector' })
          return 'sub-main'
        },
      ),
    }))
    await showPods()
    const input = await screen.findByRole('textbox', { name: 'Label selector' })
    await userEvent.type(input, 'app==={enter}')
    expect(await screen.findByRole('alert')).toHaveTextContent('invalid label selector')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(usePanes.getState().panes[0].labelSelector).toBe('app===')
  })

  it('feeds the namespace multi-select from a namespaces subscription', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(() => t, 'list', async () => 'sub-main'),
    }))
    await showPods()
    await userEvent.click(await screen.findByRole('button', { name: 'Namespaces' }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'kube-system' }))
    expect(usePanes.getState().panes[0].namespaces).toEqual(['kube-system'])
    await waitFor(() => expect(mainQueries(t).at(-1)?.namespaces).toEqual(['kube-system']))
    expect(screen.queryByRole('note')).toBeNull()
  })

  it('falls back to the cluster default namespace when namespaces are forbidden', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(() => t, 'forbidden', async () => 'sub-main'),
    }))
    await showPods()
    expect(await screen.findByRole('note')).toHaveTextContent('No permission to list namespaces')
    await userEvent.click(screen.getByRole('button', { name: 'Namespaces' }))
    const items = await screen.findAllByRole('menuitemcheckbox')
    expect(items.map((i) => i.textContent)).toEqual(['All namespaces', 'team-a'])
  })

  it('debounces search by 150ms before resubscribing', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(() => t, 'list', async () => 'sub-main'),
    }))
    await showPods()
    const box = await screen.findByRole('searchbox', { name: 'Search' })
    await waitFor(() => expect(mainQueries(t)).toHaveLength(1))
    vi.useFakeTimers()
    try {
      fireEvent.change(box, { target: { value: 'w' } })
      act(() => vi.advanceTimersByTime(100))
      fireEvent.change(box, { target: { value: 'web' } })
      expect(usePanes.getState().panes[0].search).toBe('')
      act(() => vi.advanceTimersByTime(149))
      expect(usePanes.getState().panes[0].search).toBe('')
      act(() => vi.advanceTimersByTime(1))
      expect(usePanes.getState().panes[0].search).toBe('web')
    } finally {
      vi.useRealTimers()
    }
    await waitFor(() => expect(mainQueries(t).at(-1)?.search).toBe('web'))
    expect(mainQueries(t)).toHaveLength(2)
  })

  it('shows "Syncing pods…" while Subscribe is pending, then the count', async () => {
    let t!: MemoryTransport
    let resolve: (id: string) => void = () => {}
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(() => t, 'list', () => new Promise<string>((r) => (resolve = r))),
    }))
    await showPods()
    expect((await screen.findAllByText('Syncing pods…')).length).toBeGreaterThan(0)
    expect(screen.queryByText(/0 items/)).toBeNull()
    act(() => t.emit({ type: 'snapshot', subId: 'sub-main', columns: [{ name: 'Name', type: 'string' }], rows: [podRow('web')] }))
    await act(async () => resolve('sub-main'))
    expect(await screen.findByText('1 item')).toBeInTheDocument()
    expect(screen.queryByText('Syncing pods…')).toBeNull()
  })

  it('an external search / label selector write sticks and shows in the inputs', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(() => t, 'list', async () => 'sub-main'),
    }))
    await showPods()
    const box = await screen.findByRole('searchbox', { name: 'Search' })
    const sel = screen.getByRole('textbox', { name: 'Label selector' })
    act(() => usePanes.getState().update('pane-1', { search: 'restored', labelSelector: 'app=web' }))
    expect(box).toHaveValue('restored')
    expect(sel).toHaveValue('app=web')
    await act(() => new Promise((r) => setTimeout(r, 300)))
    expect(usePanes.getState().panes[0].search).toBe('restored')
    expect(usePanes.getState().panes[0].labelSelector).toBe('app=web')
    // The user's own edits still go through.
    fireEvent.change(box, { target: { value: 'mine' } })
    await waitFor(() => expect(usePanes.getState().panes[0].search).toBe('mine'))
  })

  it('resets sort, hidden columns and row selection when the resource type changes', async () => {
    let t!: MemoryTransport
    ;({ t } = await renderWithSpar(<Workspace />, {
      Subscribe: subscribe(
        () => t,
        'list',
        async (q) => {
          const id = `sub-${q.gvr.resource}`
          t.emit({ type: 'snapshot', subId: id, columns: [{ name: 'Name', type: 'string' }, { name: 'Namespace', type: 'string' }], rows: [podRow('web')] })
          return id
        },
      ),
    }))
    await showPods()
    const box = await screen.findByRole('checkbox', { name: 'Select web' })
    await userEvent.click(box)
    expect(box).toBeChecked()
    act(() => usePanes.getState().update('pane-1', { sort: { column: 'Name', desc: true }, hiddenColumns: ['Namespace'] }))
    act(() => usePanes.getState().update('pane-1', { gvr: { group: 'apps', version: 'v1', resource: 'deployments' } }))
    expect(await screen.findByRole('checkbox', { name: 'Select web' })).not.toBeChecked()
    expect(screen.getByRole('columnheader', { name: /Namespace/ })).toBeInTheDocument()
    expect(usePanes.getState().panes[0].sort).toBeNull()
  })
})

function podRow(name: string): Row {
  return { ...nsRow(name), namespace: 'default' }
}
