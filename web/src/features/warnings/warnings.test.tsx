import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { ResourceTable } from '@/features/resources/ResourceTable'
import { PodOverview } from '@/features/details/overviews/PodOverview'
import { WarningCell } from '@/features/resources/cells/WarningCell'
import { usePanes } from '@/state/panes'
import { applyEvent, EMPTY_ROWS } from '@/state/rows'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import type { ObjectWarning, Row, WarningSummary } from '@/transport/types'
import { usePodWarnings, WARNINGS_POLL_MS } from './useWarnings'
import { WarningsSection } from './WarningsSection'

const warning = (over: Partial<ObjectWarning> = {}): ObjectWarning => ({
  apiVersion: 'v1',
  kind: 'Pod',
  namespace: 'ml',
  name: 'web-1',
  uid: 'u1',
  reason: 'BackOff',
  message: 'Back-off restarting',
  count: 3,
  lastSeen: new Date(Date.now() - 60_000).toISOString(),
  ...over,
})

const row: Row = {
  key: 'c1/u1',
  uid: 'u1',
  cluster: 'c1',
  namespace: 'ml',
  name: 'web-1',
  resourceVersion: '1',
  cells: ['web-1'],
  status: 'ok',
  createdAt: '2026-10-20T00:00:00Z',
  labels: {},
}

const pods = { group: '', version: 'v1', resource: 'pods' }

describe('WarningCell', () => {
  it('shows the Warning event of this pod, not of an earlier one with its name', () => {
    const { rerender } = render(<WarningCell row={row} event={warning()} />)
    expect(screen.getByRole('img')).toHaveAttribute('title', 'BackOff: Back-off restarting (×3)')
    rerender(<WarningCell row={{ ...row, warning: 'Evicted' }} event={warning({ count: 1 })} />)
    expect(screen.getByRole('img')).toHaveAttribute('title', 'Evicted\nBackOff: Back-off restarting')
    rerender(<WarningCell row={row} event={warning({ uid: 'older' })} />)
    expect(screen.queryByRole('img')).toBeNull()
  })
})

describe('static pods', () => {
  // The kubelet's events carry the config hash, not the mirror pod's UID.
  const mirrored = warning({ uid: 'hash', count: 1 })

  it('are matched by their mirror UID in the table', () => {
    render(<WarningCell row={{ ...row, mirrorUid: 'hash' }} event={mirrored} />)
    expect(screen.getByRole('img')).toHaveAttribute('title', 'BackOff: Back-off restarting')
  })

  it('are matched by their mirror annotation in the detail panel', async () => {
    await renderWithSpar(
      <PodOverview
        paneId="pane-1"
        objRef={{ cluster: 'c1', gvr: pods, namespace: 'ml', name: 'web-1' }}
        object={{
          apiVersion: 'v1',
          kind: 'Pod',
          metadata: { name: 'web-1', namespace: 'ml', uid: 'u1', annotations: { 'kubernetes.io/config.mirror': 'hash' } },
          spec: {},
          status: {},
        }}
        onSelect={() => {}}
      />,
      { Warnings: async () => ({ total: 1, objects: [mirrored] }), Events: async () => [] },
    )
    expect(await screen.findByTitle('BackOff: Back-off restarting')).toBeInTheDocument()
  })
})

describe('pod table warnings', () => {
  fakeLayout()

  function Table() {
    const state = applyEvent(EMPTY_ROWS, { type: 'snapshot', subId: 's', columns: [{ name: 'Name', type: 'string' }], rows: [row] })
    return <ResourceTable paneId="pane-1" state={state} onSelect={() => {}} warnings={usePodWarnings('pane-1')} />
  }

  it('marks the pod that has Warning events', async () => {
    const { t } = await renderWithSpar(<Table />, {
      Warnings: async () => ({
        total: 2,
        objects: [warning(), warning({ kind: 'Node', apiVersion: 'v1', name: 'n1', namespace: '' })],
      }),
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: pods, namespaces: ['ml'] }))
    expect(await screen.findByRole('img', { name: /BackOff/ })).toBeInTheDocument()
    expect(t.calls).toContainEqual(['Warnings', 'c1', ['ml']])
  })

  it('has no marker, and no noise, when events may not be listed', async () => {
    const { t } = await renderWithSpar(<Table />, {
      Warnings: async () => Promise.reject(new SparError('forbidden', 'no')),
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: pods }))
    await screen.findByText('web-1')
    await act(async () => {})
    expect(t.calls.some((c) => c[0] === 'Warnings')).toBe(true)
    expect(screen.queryByRole('img')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('asks nothing of a cluster that is not connected', async () => {
    const { t } = await renderWithSpar(<Table />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
    })
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', view: 'resources', gvr: pods }))
    await screen.findByText('web-1')
    expect(t.calls.some((c) => c[0] === 'Warnings')).toBe(false)
  })
})

describe('pod detail', () => {
  it('shows the latest Warning event with its reason and message', async () => {
    await renderWithSpar(
      <PodOverview
        paneId="pane-1"
        objRef={{ cluster: 'c1', gvr: pods, namespace: 'ml', name: 'web-1' }}
        object={{ apiVersion: 'v1', kind: 'Pod', metadata: { name: 'web-1', namespace: 'ml', uid: 'u1' }, spec: {}, status: {} }}
        onSelect={() => {}}
      />,
      { Warnings: async () => ({ total: 3, objects: [warning()] }), Events: async () => [] },
    )
    expect(await screen.findByTitle('BackOff: Back-off restarting (×3)')).toBeInTheDocument()
  })
})

describe('WarningsSection', () => {
  const show = (handler: () => Promise<WarningSummary>) =>
    renderWithSpar(<WarningsSection paneId="pane-1" cluster="c1" />, {
      Warnings: handler,
      ListResourceTypes: async () => [{ gvr: pods, kind: 'Pod', namespaced: true } as never],
    })

  it('counts the events and links each involved object', async () => {
    const many = Array.from({ length: 22 }, (_, i) => warning({ name: `p${i}`, uid: `${i}` }))
    await show(async () => ({ total: 40, objects: [warning({ kind: 'Unknown', name: 'x', namespace: '' }), ...many] }))
    const section = await screen.findByRole('region', { name: 'Warning events' })
    expect(await within(section).findByText('Warning events (40)')).toBeInTheDocument()
    expect(within(section).getAllByRole('listitem')).toHaveLength(20)
    expect(within(section).getByText('and 3 more objects')).toBeInTheDocument()
    expect(within(section).queryByRole('link', { name: 'Unknown x' })).toBeNull()
    await userEvent.click(await within(section).findByRole('link', { name: 'Pod ml/p0' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: pods, namespace: 'ml', name: 'p0' })
  })

  it('says it is loading, not that there are none, and asks again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let syncing = true
    await show(async () => (syncing ? { total: 0, objects: [], syncing } : { total: 3, objects: [warning()] }))
    expect(await screen.findByText('Still loading events…')).toBeInTheDocument()
    expect(screen.queryByText('No warning events in the last hour.')).toBeNull()
    syncing = false
    await act(() => vi.advanceTimersByTimeAsync(WARNINGS_POLL_MS))
    expect(await screen.findByText('Warning events (3)')).toBeInTheDocument()
    expect(screen.queryByText('Still loading events…')).toBeNull()
    vi.useRealTimers()
  })

  it('says when there are none', async () => {
    await show(async () => ({ total: 0, objects: [] }))
    expect(await screen.findByText('No warning events in the last hour.')).toBeInTheDocument()
  })

  it('says why they could not be loaded', async () => {
    await show(async () => Promise.reject(new SparError('forbidden', 'events is forbidden')))
    expect(await screen.findByText('Could not load warning events: events is forbidden')).toBeInTheDocument()
  })
})
