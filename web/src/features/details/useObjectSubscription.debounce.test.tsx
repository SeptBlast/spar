import { act } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { usePane, usePanes } from '@/state/panes'
import { renderWithSpar } from '@/test/spar'
import type { ObjectRef } from '@/transport/types'
import { DETAIL_DEBOUNCE_MS, useObjectSubscription } from './useObjectSubscription'

const PODS = { group: '', version: 'v1', resource: 'pods' }
const ref = (name: string): ObjectRef => ({ cluster: 'c1', gvr: PODS, namespace: 'shop', name })

function Probe() {
  useObjectSubscription(usePane('pane-1')?.selection ?? null)
  return null
}

afterEach(() => vi.useRealTimers())

describe('useObjectSubscription', () => {
  it('subscribes only where a quickly moving selection settles', async () => {
    let seq = 0
    const { t } = await renderWithSpar(<Probe />, { SubscribeObject: async () => `obj-${++seq}` })
    vi.useFakeTimers()
    const select = async (name: string, after: number) => {
      await act(() => vi.advanceTimersByTimeAsync(after))
      act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, selection: ref(name) }))
    }
    const subscribed = () => t.calls.filter((c) => c[0] === 'SubscribeObject').map((c) => (c[1] as ObjectRef).name)

    await select('a', 0)
    expect(subscribed()).toEqual(['a'])
    for (const name of ['b', 'c', 'd']) await select(name, 30)
    await act(() => vi.advanceTimersByTimeAsync(DETAIL_DEBOUNCE_MS))
    expect(subscribed()).toEqual(['a', 'd'])
  })
})
