import { act, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryTransport } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'
import { ClusterRail } from './ClusterRail'
import { createClusterStore } from './clusterStore'

function info(id: string, state: ClusterInfo['state'], tags: Partial<ClusterInfo['tags']> = {}): ClusterInfo {
  return {
    id,
    name: id,
    server: `https://${id}.example:6443`,
    defaultNamespace: 'default',
    file: '/home/u/.kube/config',
    state,
    tags: { production: false, readOnly: false, ...tags },
  }
}

async function setup(clusters: ClusterInfo[]) {
  const t = createMemoryTransport({ ListClusters: async () => clusters, ConnectCluster: async () => {} })
  const store = createClusterStore(t)
  let stop: () => void = () => {}
  await act(async () => {
    stop = await store.getState().start()
  })
  render(<ClusterRail store={store} />)
  return { t, store, stop }
}

describe('ClusterRail', () => {
  it('renders a health dot per cluster state', async () => {
    await setup([info('alpha', 'ready'), info('beta', 'connecting'), info('gamma', 'auth_expired')])
    expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-ok')
    expect(screen.getByTestId('health-dot-beta')).toHaveClass('bg-status-pending', 'animate-pulse')
    expect(screen.getByTestId('health-dot-gamma')).toHaveClass('bg-status-error')
  })

  it('maps every state to its dot colour', async () => {
    await setup([
      info('d', 'degraded'),
      info('u', 'unreachable'),
      info('x', 'disconnected'),
    ])
    expect(screen.getByTestId('health-dot-d')).toHaveClass('bg-status-warn')
    expect(screen.getByTestId('health-dot-u')).toHaveClass('bg-status-error')
    expect(screen.getByTestId('health-dot-x')).toHaveClass('bg-status-idle')
  })

  it('updates a dot from a cluster-state event', async () => {
    const { t } = await setup([info('alpha', 'connecting'), info('beta', 'ready')])
    act(() => t.emit({ type: 'cluster-state', cluster: info('alpha', 'unreachable') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-error'))
    expect(screen.getByTestId('health-dot-beta')).toHaveClass('bg-status-ok')
  })

  it('adds a cluster that first appears in a cluster-state event', async () => {
    const { t } = await setup([info('alpha', 'ready')])
    act(() => t.emit({ type: 'cluster-state', cluster: info('new-ctx', 'disconnected') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-new-ctx')).toHaveClass('bg-status-idle'))
  })

  it('marks production with a red ring and read-only with a lock', async () => {
    await setup([
      info('prod', 'ready', { production: true }),
      info('ro', 'ready', { readOnly: true }),
      info('plain', 'ready'),
    ])
    expect(screen.getByTestId('cluster-prod')).toHaveClass('ring-production')
    expect(screen.getByTestId('cluster-plain')).not.toHaveClass('ring-production')
    expect(screen.getByTestId('readonly-ro')).toBeInTheDocument()
    expect(screen.queryByTestId('readonly-plain')).toBeNull()
  })

  it('click connects, adds to the live set and focuses; dot changes only from events', async () => {
    const { t, store } = await setup([info('alpha', 'disconnected'), info('beta', 'ready')])
    await userEvent.click(screen.getByRole('button', { name: /alpha/ }))
    expect(t.calls).toContainEqual(['ConnectCluster', 'alpha'])
    const s = store.getState()
    expect(s.focusedCluster).toBe('alpha')
    expect(s.liveClusters).toEqual(expect.arrayContaining(['alpha', 'beta']))
    // No optimistic UI: still grey until the backend reports a state.
    expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-idle')
    act(() => t.emit({ type: 'cluster-state', cluster: info('alpha', 'ready') }))
    await waitFor(() => expect(screen.getByTestId('health-dot-alpha')).toHaveClass('bg-status-ok'))
    expect(screen.getByTestId('cluster-alpha')).toHaveAttribute('aria-current', 'true')
  })

  it('records a connect error on the cluster', async () => {
    const t = createMemoryTransport({
      ListClusters: async () => [info('alpha', 'disconnected')],
      ConnectCluster: async () => {
        throw new (await import('@/transport/transport')).SparError('forbidden', 'nope')
      },
    })
    const store = createClusterStore(t)
    await act(async () => {
      await store.getState().start()
    })
    await act(async () => {
      await store.getState().activate('alpha')
    })
    expect(store.getState().connectErrors.alpha?.code).toBe('forbidden')
  })

  it('keeps several clusters live (multi-live store shape)', async () => {
    const { store } = await setup([info('a', 'disconnected'), info('b', 'disconnected')])
    await act(async () => {
      await store.getState().activate('a')
      await store.getState().connect('b', { focus: false })
    })
    expect(store.getState().liveClusters).toEqual(['a', 'b'])
    expect(store.getState().focusedCluster).toBe('a')
  })

  describe('removed contexts', () => {
    afterEach(() => vi.useRealTimers())

    it('drops a disconnected cluster from the live set and prunes it after a debounced refresh', async () => {
      vi.useFakeTimers({ shouldAdvanceTime: true })
      let list = [info('a', 'ready'), info('b', 'ready')]
      const t = createMemoryTransport({ ListClusters: async () => list, ConnectCluster: async () => {} })
      const store = createClusterStore(t)
      await act(async () => {
        await store.getState().start()
      })
      render(<ClusterRail store={store} />)
      await act(async () => {
        await store.getState().activate('b')
      })
      expect(store.getState().liveClusters).toEqual(['a', 'b'])
      const listCalls = () => t.calls.filter((c) => c[0] === 'ListClusters').length
      const before = listCalls()

      // Context b is removed from the kubeconfig: the backend's last word is
      // a disconnected cluster-state, then b is absent from ListClusters.
      list = [info('a', 'ready')]
      act(() => {
        t.emit({ type: 'cluster-state', cluster: info('b', 'disconnected') })
        t.emit({ type: 'cluster-state', cluster: info('b', 'disconnected') })
      })
      expect(store.getState().liveClusters).toEqual(['a'])
      expect(store.getState().focusedCluster).toBeNull()
      // Debounced: nothing reloaded yet.
      expect(listCalls()).toBe(before)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(300)
      })
      expect(listCalls()).toBe(before + 1)
      expect(screen.queryByTestId('cluster-b')).toBeNull()
      expect(screen.getByTestId('cluster-a')).toBeInTheDocument()
    })
  })
})
