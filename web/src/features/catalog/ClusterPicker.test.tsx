import { act, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { beforeEach, describe, expect, it } from 'vitest'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { clusterInfo } from '@/test/spar'
import { createMemoryTransport } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'
import { ClusterPicker } from './ClusterPicker'
import { useClusterListPrefs } from './listPrefs'

async function setup(clusters: ClusterInfo[]) {
  const t = createMemoryTransport({ ListClusters: async () => clusters, ConnectCluster: async () => {}, GetHotbar: async () => [] })
  const store = createClusterStore(t)
  await act(async () => {
    await store.getState().start()
  })
  render(<ClusterPicker store={store} />)
  return { t, store }
}

beforeEach(() => useClusterListPrefs.setState({ sort: 'source', hideUnreachable: false }))

describe('ClusterPicker', () => {
  it('lists every context with a readable name; a click connects; search filters', async () => {
    const { t, store } = await setup([
      clusterInfo('arn:aws:eks:ap-south-1:1234:cluster/uat', { provider: 'eks', state: 'disconnected' }),
      clusterInfo('kind-dev', { state: 'disconnected', server: 'https://127.0.0.1:6443' }),
    ])
    const list = screen.getByRole('list', { name: 'Clusters' })
    expect(within(list).getByText('uat')).toBeInTheDocument()
    expect(within(list).getByText('ap-south-1 · 1234')).toBeInTheDocument()
    expect(screen.getByRole('searchbox', { name: 'Search clusters' })).not.toHaveAttribute('placeholder')

    await userEvent.type(screen.getByRole('searchbox', { name: 'Search clusters' }), 'kind')
    expect(within(list).queryByText('uat')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Connect kind-dev' }))
    expect(t.calls).toContainEqual(['ConnectCluster', 'kind-dev'])
    expect(store.getState().focusedCluster).toBe('kind-dev')
  })

  it('follows the hide-unreachable preference', async () => {
    useClusterListPrefs.setState({ hideUnreachable: true })
    await setup([clusterInfo('up', { state: 'disconnected' }), clusterInfo('down', { state: 'unreachable' })])
    expect(screen.getByRole('button', { name: 'Connect up' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Connect down' })).toBeNull()
  })
})
