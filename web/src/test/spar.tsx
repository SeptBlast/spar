import { act, render } from '@testing-library/react'
import { afterAll, beforeAll } from 'vitest'
import type { ReactNode } from 'react'
import { SparProvider } from '@/app/SparContext'
import { createClusterStore } from '@/features/clusters/clusterStore'
import { createDockStore } from '@/features/dock/dockStore'
import { initialPanesState, usePanes } from '@/state/panes'
import { createMemoryTransport, type MemoryHandlers } from '@/transport/memory'
import type { ClusterInfo, ClusterTags } from '@/transport/types'

export function clusterInfo(id: string, over: Partial<ClusterInfo> = {}): ClusterInfo {
  return {
    id,
    name: id,
    server: `https://${id}.example:6443`,
    defaultNamespace: 'team-a',
    file: '/home/u/.kube/config',
    source: '/home/u/.kube/config',
    provider: 'generic',
    state: 'ready',
    tags: { production: false, readOnly: false },
    ...over,
  }
}

/** boundTags is a stored entry of the cluster, as GetSettings returns one. */
export const boundTags = (info: ClusterInfo, tags: ClusterTags): ClusterTags => ({ ...tags, file: info.file, context: info.name })

/**
 * renderWithSpar renders `ui` inside a SparProvider backed by a memory
 * transport with one ready cluster `c1`, focused, a fresh pane store and a
 * fresh dock store.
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
  const dock = createDockStore(t, clusters)
  await act(async () => {
    await clusters.getState().start()
    clusters.getState().focus('c1')
  })
  const r = render(
    <SparProvider transport={t} clusters={clusters} dock={dock}>
      {ui}
    </SparProvider>,
  )
  return { ...r, t, clusters, dock }
}

/**
 * fakeLayout gives every element a 1000x600 box for the enclosing describe
 * (or file): jsdom has no layout, so the row virtualiser would render nothing.
 */
export function fakeLayout() {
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
}
