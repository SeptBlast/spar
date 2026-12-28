import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { initialPanesState, usePanes } from '@/state/panes'
import type { Query, ResourceType, Row } from '@/transport/types'
import { Workspace as SplitWorkspace } from './Workspace'

const NODES = { group: '', version: 'v1', resource: 'nodes' }
const NODE_TYPE: ResourceType = { gvr: NODES, kind: 'Node', namespaced: false, verbs: ['list'], category: 'Cluster', columns: [] }

function node(cluster: string, name: string): Row {
  return {
    key: `${cluster}//${name}`,
    uid: `${cluster}-${name}`,
    cluster,
    namespace: '',
    name,
    resourceVersion: '1',
    cells: [],
    status: 'ok',
    createdAt: '2026-10-20T00:00:00Z',
    labels: {},
  }
}

fakeLayout()

beforeEach(() => usePanes.setState(initialPanesState()))

async function render() {
  const subs: Query[] = []
  const r = await renderWithSpar(<SplitWorkspace />, {
    ListClusters: async () => [
      clusterInfo('c1', { name: 'dev' }),
      clusterInfo('c2', { name: 'prod', tags: { production: true, readOnly: true } }),
    ],
    ListResourceTypes: async () => [NODE_TYPE],
    Subscribe: async (q) => {
      subs.push(q)
      const id = `sub-${subs.length}`
      const rows = q.clusters.flatMap((c) => [node(c, `${c}-n1`)])
      setTimeout(() => r.t.emit({ type: 'snapshot', subId: id, columns: [{ name: 'Name', type: 'string' }], rows }))
      return id
    },
    Unsubscribe: async () => {},
  })
  await act(async () => {
    await r.clusters.getState().connect('c2', { focus: false })
  })
  return { ...r, subs }
}

describe('SplitWorkspace', () => {
  it('SplitWorkspace renders independent clusters per pane with production accent', async () => {
    const { subs } = await render()
    act(() => {
      usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODES })
      usePanes.getState().split('pane-1', 'h')
      usePanes.getState().update(usePanes.getState().panes[1].id, { cluster: 'c2' })
    })
    const panes = await screen.findAllByRole('region', { name: /^Pane / })
    expect(panes).toHaveLength(2)
    const [a, b] = panes
    expect(await within(a).findByText('c1-n1')).toBeInTheDocument()
    expect(await within(b).findByText('c2-n1')).toBeInTheDocument()
    expect(within(a).queryByText('production')).toBeNull()
    expect(within(b).getByText('production')).toBeInTheDocument()
    expect(b).toHaveAttribute('data-production', 'true')
    expect(within(b).getByText('read-only')).toBeInTheDocument()
    expect(subs.map((q) => q.clusters)).toEqual(expect.arrayContaining([['c1'], ['c2']]))

    // Clicking a pane focuses it; the close button removes it.
    fireEvent.pointerDown(a)
    expect(usePanes.getState().focused).toBe('pane-1')
    expect(a).toHaveAttribute('data-focused', 'true')
    await userEvent.click(within(b).getByRole('button', { name: 'Close pane' }))
    expect(screen.getAllByRole('region', { name: /^Pane / })).toHaveLength(1)
    // The last pane has no close button.
    expect(screen.queryByRole('button', { name: 'Close pane' })).toBeNull()
  })

  it('three panes on three clusters keep their own filters and guards', async () => {
    const CONFIGMAPS = { group: '', version: 'v1', resource: 'configmaps' }
    const last = new Map<string, Query>()
    let seq = 0
    const r = await renderWithSpar(<SplitWorkspace />, {
      ListClusters: async () => [
        clusterInfo('c1', { name: 'dev' }),
        clusterInfo('c2', { name: 'prod', tags: { production: true, readOnly: false } }),
        clusterInfo('c3', { name: 'audit', tags: { production: false, readOnly: true } }),
      ],
      ListResourceTypes: async () => [
        { gvr: CONFIGMAPS, kind: 'ConfigMap', namespaced: true, verbs: ['list'], category: 'Config', columns: [] },
      ],
      Subscribe: async (q) => {
        const id = `sub-${++seq}`
        let rows: Row[] = []
        if (q.gvr.resource === CONFIGMAPS.resource) {
          const [cluster] = q.clusters
          last.set(cluster, q)
          // Filter like the backend, so a leaked filter would hide or show rows.
          rows = ['team-a', 'team-b']
            .flatMap((ns) => ['api', 'worker'].map((n) => ({ ...node(cluster, `${cluster}-${ns}-${n}`), namespace: ns })))
            .filter((row) => (q.namespaces.length === 0 || q.namespaces.includes(row.namespace)) && row.name.includes(q.search))
        }
        setTimeout(() => r.t.emit({ type: 'snapshot', subId: id, columns: [{ name: 'Name', type: 'string' }], rows }))
        return id
      },
      Unsubscribe: async () => {},
    })
    await act(async () => {
      for (const c of ['c2', 'c3']) await r.clusters.getState().connect(c, { focus: false })
    })
    act(() => {
      const panes = usePanes.getState()
      panes.update('pane-1', { cluster: 'c1', gvr: CONFIGMAPS })
      panes.split('pane-1', 'h')
      panes.split('pane-1', 'h')
      const [, b, c] = usePanes.getState().panes
      panes.update('pane-1', { namespaces: ['team-a'], search: 'api' })
      panes.update(b.id, { cluster: 'c2', namespaces: ['team-b'] })
      panes.update(c.id, { cluster: 'c3', search: 'worker' })
    })

    const dev = await screen.findByRole('region', { name: 'Pane dev' })
    const prod = screen.getByRole('region', { name: 'Pane prod' })
    const audit = screen.getByRole('region', { name: 'Pane audit' })
    const shown = (pane: HTMLElement) =>
      within(pane)
        .queryAllByText(/^c\d-team-/)
        .map((e) => e.textContent)
        .sort()
    await waitFor(() => expect(shown(dev)).toEqual(['c1-team-a-api']))
    await waitFor(() => expect(shown(prod)).toEqual(['c2-team-b-api', 'c2-team-b-worker']))
    await waitFor(() => expect(shown(audit)).toEqual(['c3-team-a-worker', 'c3-team-b-worker']))

    // Typing into one pane's search leaves the other panes' filters alone.
    await userEvent.type(within(prod).getByRole('searchbox', { name: 'Search' }), 'worker')
    await waitFor(() => expect(shown(prod)).toEqual(['c2-team-b-worker']))
    expect(shown(dev)).toEqual(['c1-team-a-api'])
    expect(shown(audit)).toEqual(['c3-team-a-worker', 'c3-team-b-worker'])
    expect(within(dev).getByRole('searchbox', { name: 'Search' })).toHaveValue('api')
    expect(within(audit).getByRole('searchbox', { name: 'Search' })).toHaveValue('worker')
    expect(last.get('c1')).toMatchObject({ namespaces: ['team-a'], search: 'api' })
    expect(last.get('c2')).toMatchObject({ namespaces: ['team-b'], search: 'worker' })
    expect(last.get('c3')).toMatchObject({ namespaces: [], search: 'worker' })

    const guards = (pane: HTMLElement) => ({
      production: within(pane).queryByText('production') !== null,
      readOnly: within(pane).queryByText('read-only') !== null,
      accent: pane.getAttribute('data-production') === 'true',
    })
    expect(guards(dev)).toEqual({ production: false, readOnly: false, accent: false })
    expect(guards(prod)).toEqual({ production: true, readOnly: false, accent: true })
    expect(guards(audit)).toEqual({ production: false, readOnly: true, accent: false })
  })

  it('a merged compare pane lists every cluster with a Cluster column', async () => {
    const { subs } = await render()
    act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: NODES, compareClusters: ['c1', 'c2'] }))
    const pane = (await screen.findAllByRole('region', { name: /^Pane / }))[0]
    expect(await within(pane).findByText('c2-n1')).toBeInTheDocument()
    expect(within(pane).getByText('c1-n1')).toBeInTheDocument()
    expect(within(pane).getByRole('columnheader', { name: /Cluster/ })).toBeInTheDocument()
    expect(within(pane).getByText(/Comparing 2 clusters/)).toBeInTheDocument()
    expect(subs.at(-1)?.clusters).toEqual(['c1', 'c2'])
    await userEvent.click(within(pane).getByRole('button', { name: 'Stop comparing' }))
    expect(usePanes.getState().panes[0].compareClusters).toBeUndefined()
  })
})
