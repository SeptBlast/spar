import { act, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { DetailPanel } from '@/features/details/DetailPanel'
import { NavTree } from '@/features/nav/NavTree'
import { usePanes } from '@/state/panes'
import { clusterInfo, fakeLayout, renderWithSpar } from '@/test/spar'
import { SparError } from '@/transport/transport'
import { Workspace } from './Workspace'

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

const PODS = { group: '', version: 'v1', resource: 'pods' }
const CLUSTER_CALLS = ['Subscribe', 'SubscribeObject', 'ListResourceTypes', 'Events', 'Get', 'ClusterSummary']

/**
 * Spar never contacts a cluster without a user action: a cluster that is
 * focused but not live and ready gets no cluster-scoped calls, and the pane
 * offers an explicit Connect button instead.
 */
describe('connect gate', () => {
  fakeLayout()

  it('a failed connect makes no cluster calls and shows a Connect placeholder; Connect retries once', async () => {
    let fail = true
    const connect = vi.fn(async () => {
      if (fail) throw new SparError('auth_expired', 'getting credentials: exec: login required')
    })
    const { t, clusters } = await renderWithSpar(
      <>
        <ul role="group">
          <NavTree clusterId="c1" />
        </ul>
        <Workspace />
        <DetailPanel paneId="pane-1" />
      </>,
      {
        ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
        ConnectCluster: connect,
        ListResourceTypes: async () => [],
        Subscribe: async () => 'sub-1',
      },
    )
    await act(async () => {
      await clusters.getState().activate('c1')
    })
    act(() =>
      usePanes.getState().update('pane-1', {
        gvr: PODS,
        selection: { cluster: 'c1', gvr: PODS, namespace: 'default', name: 'web' },
      }),
    )
    expect(clusters.getState().focusedCluster).toBe('c1')
    expect(connect).toHaveBeenCalledTimes(1)
    expect(t.calls.filter((c) => CLUSTER_CALLS.includes(c[0] as string))).toEqual([])

    expect(screen.getByRole('alert')).toHaveTextContent('getting credentials: exec: login required')
    const btn = screen.getByRole('button', { name: 'Connect c1' })

    fail = false
    await userEvent.click(btn)
    expect(connect).toHaveBeenCalledTimes(2)
    expect(connect).toHaveBeenLastCalledWith('c1')
  })

  it('a disconnected focused cluster (e.g. dropped) is not subscribed until it is live and ready', async () => {
    const { t, clusters } = await renderWithSpar(<Workspace />, {
      ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })],
      Subscribe: async () => 'sub-1',
    })
    act(() => {
      clusters.getState().focus('c1')
      usePanes.getState().update('pane-1', { gvr: PODS })
    })
    expect(t.calls.some((c) => c[0] === 'Subscribe')).toBe(false)
    expect(screen.getByRole('button', { name: 'Connect c1' })).toBeInTheDocument()
  })
})
