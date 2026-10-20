import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import type { MemoryTransport } from '@/transport/memory'
import type { Query, Row, RowStatus } from '@/transport/types'
import { ApplicationsView } from './ApplicationsView'

function row(name: string, status: RowStatus, labels: Record<string, string>, namespace = 'default'): Row {
  return {
    key: `c1/${namespace}/${name}`,
    uid: name,
    cluster: 'c1',
    namespace,
    name,
    resourceVersion: '1',
    cells: [],
    status,
    createdAt: '2026-10-20T00:00:00Z',
    labels,
  }
}

const PART_OF = 'app.kubernetes.io/part-of'
const NAME = 'app.kubernetes.io/name'

const ROWS: Record<string, Row[]> = {
  deployments: [
    row('shop-api', 'ok', { [PART_OF]: 'shop', [NAME]: 'api', app: 'ignored' }),
    row('shop-web', 'warn', { [PART_OF]: 'shop', [NAME]: 'web' }),
    row('grafana', 'ok', { [NAME]: 'grafana', app: 'not-this' }),
    row('legacy', 'ok', { app: 'legacy' }),
    row('loose', 'ok', {}),
  ],
  statefulsets: [row('shop-db', 'error', { [PART_OF]: 'shop' })],
  daemonsets: [row('node-agent', 'warn', { app: 'legacy' }, 'kube-system')],
}

function subscribe(t: () => MemoryTransport) {
  return async (q: Query) => {
    const id = `sub-${q.gvr.resource}`
    // Let the test take hold of the transport first.
    await new Promise((r) => setTimeout(r, 0))
    t().emit({ type: 'snapshot', subId: id, rows: ROWS[q.gvr.resource] ?? [] })
    return id
  }
}

describe('ApplicationsView', () => {
  it('ApplicationsView groups by part-of then name and rolls up health', async () => {
    let t!: MemoryTransport
    const r = await renderWithSpar(<ApplicationsView paneId="pane-1" />, {
      Subscribe: subscribe(() => t),
    })
    t = r.t
    const list = await screen.findByRole('list', { name: 'Applications' })
    await waitFor(() =>
      expect(
        within(list)
          .getAllByRole('heading')
          .map((h) => h.textContent),
      ).toEqual(['grafana', 'legacy', 'shop', 'Other']),
    )

    // Subscribes to the three workload kinds, all namespaces, of the pane's cluster.
    const subs = t.calls.filter((c) => c[0] === 'Subscribe').map((c) => c[1] as Query)
    expect(subs.map((q) => `${q.gvr.group}/${q.gvr.resource}`).sort()).toEqual([
      'apps/daemonsets',
      'apps/deployments',
      'apps/statefulsets',
    ])
    expect(subs.every((q) => q.clusters[0] === 'c1' && q.namespaces.length === 0)).toBe(true)

    const app = (name: string) =>
      screen.getByRole('listitem', {
        name: new RegExp(`^${name} application`),
      })
    // part-of wins over name and app; error beats warn.
    expect(app('shop')).toHaveAttribute('data-health', 'error')
    expect(
      within(app('shop'))
        .getAllByRole('button')
        .map((b) => b.textContent),
    ).toEqual([
      expect.stringContaining('shop-api'),
      expect.stringContaining('shop-web'),
      expect.stringContaining('shop-db'),
    ])
    // name wins over app.
    expect(app('grafana')).toHaveAttribute('data-health', 'ok')
    // app is the last fallback; warn without error rolls up to warn.
    expect(app('legacy')).toHaveAttribute('data-health', 'warn')
    expect(within(app('legacy')).getAllByRole('button')).toHaveLength(2)
    // Unlabelled workloads go under Other.
    expect(within(app('Other')).getByRole('button', { name: /loose/ })).toBeInTheDocument()

    // Clicking a workload opens it in the pane with the detail selection set.
    await userEvent.click(within(app('shop')).getByRole('button', { name: /shop-db/ }))
    const pane = usePanes.getState().panes[0]
    const STS = { group: 'apps', version: 'v1', resource: 'statefulsets' }
    expect(pane.view).toBe('resources')
    expect(pane.cluster).toBe('c1')
    expect(pane.gvr).toEqual(STS)
    expect(pane.selection).toEqual({
      cluster: 'c1',
      gvr: STS,
      namespace: 'default',
      name: 'shop-db',
    })
  })

  it('unsubscribes when the view is left', async () => {
    let t!: MemoryTransport
    const r = await renderWithSpar(<ApplicationsView paneId="pane-1" />, {
      Subscribe: subscribe(() => t),
    })
    t = r.t
    await screen.findByRole('list', { name: 'Applications' })
    await waitFor(() => expect(t.calls.filter((c) => c[0] === 'Subscribe')).toHaveLength(3))
    r.unmount()
    await waitFor(() =>
      expect(
        t.calls
          .filter((c) => c[0] === 'Unsubscribe')
          .map((c) => c[1])
          .sort(),
      ).toEqual(['sub-daemonsets', 'sub-deployments', 'sub-statefulsets']),
    )
  })

  it('tolerates a workload kind the cluster does not serve', async () => {
    let t!: MemoryTransport
    const r = await renderWithSpar(<ApplicationsView paneId="pane-1" />, {
      Subscribe: async (q: Query) => {
        if (q.gvr.resource === 'daemonsets')
          throw JSON.stringify({
            code: 'not_found',
            message: 'daemonsets not served',
          })
        return subscribe(() => t)(q)
      },
    })
    t = r.t
    expect(await screen.findByRole('listitem', { name: /^shop application/ })).toBeInTheDocument()
    expect(screen.getByRole('note')).toHaveTextContent('daemonsets not served')
  })
})
