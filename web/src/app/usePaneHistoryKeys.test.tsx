import { act, renderHook } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { initialPanesState, usePanes } from '@/state/panes'
import { usePaneHistoryKeys } from './usePaneHistoryKeys'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const pane = () => usePanes.getState().panes[0]
const press = (init: KeyboardEventInit) => act(() => void window.dispatchEvent(new KeyboardEvent('keydown', init)))

beforeEach(() => usePanes.setState(initialPanesState()))

describe('usePaneHistoryKeys', () => {
  it('⌘[ goes back and ⌘] goes forward in the focused pane', () => {
    renderHook(() => usePaneHistoryKeys())
    usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS })
    usePanes.getState().navigate('pane-1', { namespaces: ['shop'] })
    press({ key: '[', code: 'BracketLeft', metaKey: true })
    expect(pane().namespaces).toEqual([])
    press({ key: ']', code: 'BracketRight', metaKey: true })
    expect(pane().namespaces).toEqual(['shop'])
    // A plain bracket is typing, not a chord.
    press({ key: '[', code: 'BracketLeft' })
    expect(pane().namespaces).toEqual(['shop'])
  })
})
