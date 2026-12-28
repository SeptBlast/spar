import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { setLeaveGuard } from '@/features/editor/leaveGuard'
import { initialPanesState, usePanes } from '@/state/panes'
import { createMemoryTransport } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import { startCompare } from './useCompare'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const selection = { cluster: 'c1', gvr: PODS, namespace: 'shop', name: 'web' }

describe('startCompare side by side with unsaved YAML edits', () => {
  let asked: (() => void)[]
  let remove: () => void

  // As the editor's guard: it keeps `proceed` and unregisters before calling it.
  const discard = () => {
    remove()
    asked[0]()
  }

  const start = () =>
    startCompare(
      createMemoryTransport({
        Subscribe: async () => {
          throw new SparError('invalid', 'columns differ')
        },
      }),
      { paneId: 'pane-1', gvr: PODS, clusters: ['c1', 'c2', 'c3'] },
    )

  beforeEach(() => {
    usePanes.setState(initialPanesState())
    usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, selection })
    asked = []
    remove = setLeaveGuard((proceed) => asked.push(proceed))
  })
  afterEach(() => remove())

  it('asks once and changes nothing until the user discards', async () => {
    const before = usePanes.getState().panes
    await start()
    expect(asked).toHaveLength(1)
    expect(usePanes.getState().panes).toBe(before)

    discard()
    expect(asked).toHaveLength(1)
    const { panes, focused } = usePanes.getState()
    expect(panes.map((p) => p.cluster)).toEqual(['c1', 'c2', 'c3'])
    expect(new Set(panes.map((p) => p.linkGroup)).size).toBe(1)
    expect(panes[0].linkGroup).toBeDefined()
    expect(focused).toBe('pane-1')
  })
})
