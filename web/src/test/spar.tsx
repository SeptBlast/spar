import { act, render } from '@testing-library/react'
import type { ReactNode } from 'react'
import { SparProvider } from '@/app/SparContext'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { initialPanesState, usePanes } from '@/state/panes'
import { createMemoryTransport, type MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo } from '@/transport/types'

export function clusterInfo(id: string, over: Partial<ClusterInfo> = {}): ClusterInfo {
  return {
    id,
    name: id,
    server: `https://${id}.example:6443`,
    defaultNamespace: 'team-a',
    file: '/home/u/.kube/config',
    state: 'ready',
    tags: { production: false, readOnly: false },
    ...over,
  }
}

/**
 * renderWithSpar renders `ui` inside a SparProvider backed by a memory
 * transport with one ready cluster `c1`, focused, and a fresh pane store.
 */
export async function renderWithSpar(ui: ReactNode, handlers: MemoryHandlers = {}) {
  usePanes.setState(initialPanesState())
  const t = createMemoryTransport({
    ListClusters: async () => [clusterInfo('c1')],
    ConnectCluster: async () => {},
    Unsubscribe: async () => {},
    ...handlers,
  })
  const clusters = createClusterStore(t)
  await act(async () => {
    await clusters.getState().start()
    clusters.getState().focus('c1')
  })
  const r = render(
    <SparProvider transport={t} clusters={clusters}>
      {ui}
    </SparProvider>,
  )
  return { ...r, t, clusters }
}
