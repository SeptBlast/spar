import { beforeEach, describe, expect, it } from 'vitest'
import { initialPanesState, usePanes } from './panes'

const V1 = { group: 'x.io', version: 'v1', resource: 'widgets' }
const V2 = { ...V1, version: 'v2' }

describe('linked panes and the resource type guard', () => {
  let other: string
  const gvrs = () => usePanes.getState().panes.map((p) => p.gvr)

  beforeEach(() => {
    usePanes.setState(initialPanesState())
    const s = usePanes.getState()
    s.update('pane-1', { gvr: V1 })
    s.split('pane-1', 'h')
    other = usePanes.getState().focused
    s.linkFilters('g', ['pane-1', other])
  })

  it('a version change or an unserved type stays in its own pane', () => {
    usePanes.getState().update(other, { gvr: V2 })
    expect(gvrs()).toEqual([V1, V2])
    usePanes.getState().update(other, { gvr: null })
    expect(gvrs()).toEqual([V1, null])
  })

  it('a new resource type is still shared', () => {
    const pods = { group: '', version: 'v1', resource: 'pods' }
    usePanes.getState().update(other, { gvr: pods })
    expect(gvrs()).toEqual([pods, pods])
  })
})
