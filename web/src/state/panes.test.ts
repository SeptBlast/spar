import { beforeEach, describe, expect, it } from 'vitest'
import { initialPanesState, usePanes } from './panes'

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

  it('keeps sort and hidden columns given in the same patch (workspace restore)', () => {
    usePanes.getState().update('pane-1', { gvr: DEPLOYS, sort: { column: 'Ready', desc: false }, hiddenColumns: ['Age'] })
    expect(pane().sort).toEqual({ column: 'Ready', desc: false })
    expect(pane().hiddenColumns).toEqual(['Age'])
  })
})
