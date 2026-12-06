import { beforeEach, describe, expect, it } from 'vitest'
import { initialPanesState, usePanes } from '@/state/panes'
import { createMemoryTransport } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import { startCompare } from './useCompare'

const DEPLOYS = { group: 'apps', version: 'v1', resource: 'deployments' }
const CRS = { group: 'x.io', version: 'v1', resource: 'widgets' }

beforeEach(() => {
  usePanes.setState(initialPanesState())
  usePanes.getState().update('pane-1', { cluster: 'a', gvr: DEPLOYS, namespaces: ['ml'] })
})

function transport() {
  return createMemoryTransport({
    Subscribe: async (q) => {
      if (q.gvr.resource === 'widgets') throw new SparError('invalid', 'columns differ between clusters')
      return 'sub-1'
    },
    Unsubscribe: async () => {},
  })
}

describe('startCompare', () => {
  it('merges into one pane when the columns match', async () => {
    const t = transport()
    const r = await startCompare(t, { paneId: 'pane-1', gvr: DEPLOYS, clusters: ['a', 'b'] })
    expect(r).toEqual({ mode: 'merged', paneIds: ['pane-1'] })
    expect(usePanes.getState().panes[0]).toMatchObject({ compareClusters: ['a', 'b'], gvr: DEPLOYS })
    // The probe subscription is released; the pane subscribes itself.
    expect(t.calls).toContainEqual(['Unsubscribe', 'sub-1'])
  })

  it('useCompare falls back to side-by-side on invalid', async () => {
    usePanes.getState().update('pane-1', { gvr: CRS })
    const r = await startCompare(transport(), { paneId: 'pane-1', gvr: CRS, clusters: ['a', 'b', 'c'] })
    expect(r.mode).toBe('side-by-side')
    const s = usePanes.getState()
    expect(s.panes.map((p) => p.cluster)).toEqual(['a', 'b', 'c'])
    expect(r.paneIds).toEqual(s.panes.map((p) => p.id))
    const group = s.panes[0].linkGroup
    expect(group).toBeTruthy()
    expect(s.panes.every((p) => p.linkGroup === group && p.gvr?.resource === 'widgets')).toBe(true)
    expect(s.panes.every((p) => p.namespaces.join() === 'ml')).toBe(true)
  })

  it('side-by-side never exceeds four panes', async () => {
    usePanes.getState().update('pane-1', { gvr: CRS })
    const r = await startCompare(transport(), { paneId: 'pane-1', gvr: CRS, clusters: ['a', 'b', 'c', 'd'] })
    expect(usePanes.getState().panes).toHaveLength(4)
    expect(r.paneIds).toHaveLength(4)
  })

  it('side-by-side refuses more clusters than free panes instead of showing a subset', async () => {
    usePanes.getState().update('pane-1', { gvr: CRS })
    usePanes.getState().split('pane-1', 'h')
    await expect(
      startCompare(transport(), { paneId: 'pane-1', gvr: CRS, clusters: ['a', 'b', 'c', 'd'] }),
    ).rejects.toThrow(/at most 3/)
    expect(usePanes.getState().panes).toHaveLength(2)
  })
})
