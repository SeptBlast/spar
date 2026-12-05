import { beforeEach, describe, expect, it } from 'vitest'
import { initialPanesState, newPane, usePanes } from './panes'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const DEPLOYS = { group: 'apps', version: 'v1', resource: 'deployments' }
const pane = () => usePanes.getState().panes[0]
const ref = { cluster: 'c1', gvr: PODS, namespace: 'default', name: 'web' }

beforeEach(() => usePanes.setState(initialPanesState()))

describe('usePanes', () => {
  it('starts with one focused pane with no sort and no hidden columns', () => {
    expect(usePanes.getState().focused).toBe('pane-1')
    expect(pane().sort).toBeNull()
    expect(pane().hiddenColumns).toEqual([])
  })

  it('a resource type change resets sort, hidden columns and selection', () => {
    const { update } = usePanes.getState()
    update('pane-1', { gvr: PODS })
    update('pane-1', { sort: { column: 'Restarts', desc: true }, hiddenColumns: ['Node'], selection: ref })
    update('pane-1', { gvr: { ...PODS } })
    expect(pane().sort).toEqual({ column: 'Restarts', desc: true })
    update('pane-1', { gvr: DEPLOYS })
    expect(pane().sort).toBeNull()
    expect(pane().hiddenColumns).toEqual([])
    expect(pane().selection).toBeNull()
  })

  it('a cluster change resets them too', () => {
    const { update } = usePanes.getState()
    update('pane-1', { cluster: 'c1', gvr: PODS, sort: { column: 'Name', desc: true }, hiddenColumns: ['Node'] })
    update('pane-1', { cluster: 'c2' })
    expect(pane().sort).toBeNull()
    expect(pane().hiddenColumns).toEqual([])
  })

  it('the GPU filter resets when the cluster or resource type changes', () => {
    const NODES = { group: '', version: 'v1', resource: 'nodes' }
    const { update } = usePanes.getState()
    update('pane-1', { cluster: 'c1', gvr: NODES, gpuFilter: 'family:Hopper' })
    expect(pane().gpuFilter).toBe('family:Hopper')
    update('pane-1', { search: 'x' })
    expect(pane().gpuFilter).toBe('family:Hopper')
    update('pane-1', { cluster: 'c2' })
    expect(pane().gpuFilter).toBeUndefined()
    update('pane-1', { gpuFilter: 'gpu' })
    update('pane-1', { gvr: PODS })
    expect(pane().gpuFilter).toBeUndefined()
  })

  it('keeps sort and hidden columns given in the same patch (workspace restore)', () => {
    usePanes.getState().update('pane-1', { gvr: DEPLOYS, sort: { column: 'Ready', desc: false }, hiddenColumns: ['Age'] })
    expect(pane().sort).toEqual({ column: 'Ready', desc: false })
    expect(pane().hiddenColumns).toEqual(['Age'])
  })
})

describe('pane history', () => {
  const NODES = { group: '', version: 'v1', resource: 'nodes' }

  it('navigate pushes back history; back and forward move through it', () => {
    const s = () => usePanes.getState()
    s().update('pane-1', { cluster: 'c1', gvr: PODS, search: 'web' })
    expect(s().canGoBack('pane-1')).toBe(false)
    s().navigate('pane-1', { gvr: NODES, selection: { cluster: 'c1', gvr: NODES, namespace: '', name: 'n1' } })
    expect(pane().gvr).toEqual(NODES)
    expect(s().canGoBack('pane-1')).toBe(true)
    s().back('pane-1')
    expect(pane().gvr).toEqual(PODS)
    expect(pane().search).toBe('web')
    expect(pane().selection).toBeNull()
    expect(s().canGoForward('pane-1')).toBe(true)
    s().forward('pane-1')
    expect(pane().selection?.name).toBe('n1')
    // A new navigation drops the forward history.
    s().back('pane-1')
    s().navigate('pane-1', { namespaces: ['shop'] })
    expect(s().canGoForward('pane-1')).toBe(false)
    // Back/forward at the ends are no-ops.
    s().forward('pane-1')
    expect(pane().namespaces).toEqual(['shop'])
  })

  it('caps back history at 50 entries', () => {
    const s = () => usePanes.getState()
    s().update('pane-1', { cluster: 'c1', gvr: PODS })
    for (let i = 0; i < 60; i++) s().navigate('pane-1', { namespaces: [`ns-${i}`] })
    let steps = 0
    while (s().canGoBack('pane-1')) {
      s().back('pane-1')
      steps++
    }
    expect(steps).toBe(50)
    expect(pane().namespaces).toEqual(['ns-9'])
  })

  it('a cluster change clears the selection, even one given in the same patch for another cluster', () => {
    const { update } = usePanes.getState()
    update('pane-1', { cluster: 'c1', gvr: PODS, selection: ref })
    update('pane-1', { cluster: 'c2' })
    expect(pane().selection).toBeNull()
    update('pane-1', { cluster: 'c2', selection: ref })
    expect(pane().selection).toBeNull()
    // A gvr reset by the type guard also drops it.
    update('pane-1', { cluster: 'c1', selection: ref })
    expect(pane().selection).toEqual(ref)
    update('pane-1', { gvr: null })
    expect(pane().selection).toBeNull()
  })
})

describe('pane history housekeeping', () => {
  const NODES = { group: '', version: 'v1', resource: 'nodes' }
  const s = () => usePanes.getState()

  it('an update that changes gvr, view or cluster clears the forward stack', () => {
    for (const patch of [{ gvr: DEPLOYS }, { view: 'overview' as const }, { cluster: 'c2' }]) {
      usePanes.setState(initialPanesState())
      s().update('pane-1', { cluster: 'c1', gvr: PODS })
      s().navigate('pane-1', { gvr: NODES })
      s().back('pane-1')
      expect(s().canGoForward('pane-1')).toBe(true)
      s().update('pane-1', patch)
      expect(s().canGoForward('pane-1')).toBe(false)
      expect(s().canGoBack('pane-1')).toBe(false)
    }
    // A filter-only update keeps it.
    usePanes.setState(initialPanesState())
    s().update('pane-1', { cluster: 'c1', gvr: PODS })
    s().navigate('pane-1', { gvr: NODES })
    s().back('pane-1')
    s().update('pane-1', { search: 'x' })
    expect(s().canGoForward('pane-1')).toBe(true)
  })

  it('closing a pane deletes its history', () => {
    usePanes.setState({ panes: [newPane('pane-1'), newPane('pane-2')], focused: 'pane-2' })
    s().update('pane-2', { cluster: 'c1', gvr: PODS })
    s().navigate('pane-2', { gvr: NODES })
    s().closePane('pane-2')
    expect(s().panes.map((p) => p.id)).toEqual(['pane-1'])
    expect(s().focused).toBe('pane-1')
    expect(s().history['pane-2']).toBeUndefined()
    // The last pane is never closed.
    s().closePane('pane-1')
    expect(s().panes).toHaveLength(1)
  })

  it('a cluster change resets shown columns', () => {
    s().update('pane-1', { cluster: 'c1', gvr: PODS, shownColumns: ['Ready'] })
    s().update('pane-1', { cluster: 'c2' })
    expect(pane().shownColumns).toEqual([])
  })

  it('panes split caps at 4 and close keeps one', () => {
    const st = () => usePanes.getState()
    st().update('pane-1', { cluster: 'c1', gvr: PODS, namespaces: ['ml'], selection: ref })
    expect(st().split('pane-1', 'h')).toBe(true)
    expect(st().panes).toHaveLength(2)
    const second = st().panes[1]
    // A split copies the location, not the selection, and takes focus.
    expect(second).toMatchObject({ cluster: 'c1', gvr: PODS, namespaces: ['ml'], selection: null })
    expect(st().focused).toBe(second.id)
    expect(st().splitDir).toBe('h')
    expect(st().split(second.id, 'v')).toBe(true)
    expect(st().splitDir).toBe('v')
    expect(st().split('pane-1', 'h')).toBe(true)
    expect(st().panes).toHaveLength(4)
    expect(st().split('pane-1', 'h')).toBe(false)
    expect(st().panes).toHaveLength(4)

    st().focus('pane-1')
    expect(st().focused).toBe('pane-1')
    for (const p of [...st().panes]) st().closePane(p.id)
    expect(st().panes).toHaveLength(1)
    expect(st().focused).toBe(st().panes[0].id)
  })

  it('linked panes share gvr namespaces and search', () => {
    const st = () => usePanes.getState()
    st().update('pane-1', { cluster: 'c1', gvr: PODS })
    st().split('pane-1', 'h')
    const b = st().panes[1].id
    st().update(b, { cluster: 'c2' })
    st().linkFilters('g1', ['pane-1', b])

    st().update('pane-1', { gvr: DEPLOYS, namespaces: ['ml'], search: 'web' })
    expect(st().panes[1]).toMatchObject({ cluster: 'c2', gvr: DEPLOYS, namespaces: ['ml'], search: 'web' })
    // The cluster, selection and sort stay per pane.
    st().update(b, { selection: { ...ref, cluster: 'c2', gvr: DEPLOYS }, sort: { column: 'Age', desc: true } })
    expect(st().panes[0].selection).toBeNull()
    expect(st().panes[0].sort).toBeNull()
    st().navigate(b, { search: 'api' })
    expect(st().panes[0].search).toBe('api')

    // Unlinking stops the sharing; closing a pane drops it from its group.
    st().linkFilters('g1', ['pane-1'])
    expect(st().panes[1].linkGroup).toBeUndefined()
    st().update('pane-1', { search: 'x' })
    expect(st().panes[1].search).toBe('api')
  })
})

