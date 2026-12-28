import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SparError } from '@/transport/transport'
import { usePolledCall } from './usePolledCall'

let hidden = false
beforeEach(() => {
  hidden = false
  vi.useFakeTimers()
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => (hidden ? 'hidden' : 'visible'))
})
afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
})

const tick = (ms = 0) => act(() => vi.advanceTimersByTimeAsync(ms))
const setHidden = (v: boolean) =>
  act(() => {
    hidden = v
    document.dispatchEvent(new Event('visibilitychange'))
  })

describe('usePolledCall', () => {
  it.each(['auth_expired', 'unreachable'] as const)('stops after %s until the key returns', async (code) => {
    const fetch = vi.fn(async () => {
      throw new SparError(code, 'no')
    })
    const { result, rerender } = renderHook(({ k }) => usePolledCall(k, fetch, 1000), {
      initialProps: { k: 'c1' as string | null },
    })
    await tick()
    await tick(10_000)
    setHidden(true)
    setHidden(false)
    await tick(10_000)
    expect(fetch).toHaveBeenCalledTimes(1)
    expect(result.current.error?.code).toBe(code)
    // The cluster leaves ready and comes back.
    rerender({ k: null })
    rerender({ k: 'c1' })
    await tick()
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('keeps polling after other errors', async () => {
    const fetch = vi.fn(async () => {
      throw new SparError('internal', 'no')
    })
    renderHook(() => usePolledCall('c1', fetch, 1000))
    await tick()
    await tick(1000)
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('a hung call for one key does not delay another', async () => {
    const fetch = vi.fn((k: string) => (k === 'hung' ? new Promise<string>(() => {}) : Promise.resolve(k)))
    const { result, rerender } = renderHook(({ k }) => usePolledCall(k, fetch, 1000), { initialProps: { k: 'hung' } })
    await tick()
    rerender({ k: 'live' })
    await tick()
    expect(result.current.data).toBe('live')
    expect(result.current.busy).toBe(false)
    // Still only one call for the hung key.
    rerender({ k: 'hung' })
    await tick(5000)
    expect(fetch.mock.calls.filter((c) => c[0] === 'hung')).toHaveLength(1)
    expect(result.current.busy).toBe(true)
  })
})
