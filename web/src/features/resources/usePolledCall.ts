import { useCallback, useEffect, useRef, useState } from 'react'
import { toSparError, type SparError } from '@/transport/transport'
import { useDocumentVisible } from './usePodMetrics'

export interface Polled<T> {
  /** The last successful result for the current key; kept when a later call fails. */
  data: T | null
  /** The last call's error, cleared by the next success. */
  error: SparError | null
  /** A call is in flight. */
  busy: boolean
  /** Call now, unless a call is already in flight. */
  refresh(): void
}

/**
 * usePolledCall calls `fetch(key)` now and then every `intervalMs` (0: no
 * timer, only on key change, becoming visible or refresh()) while
 * `key` is non-null and the window is visible (the pattern of
 * useNamespaceMetrics). Pass a null key for a cluster that is not usable:
 * nothing is called and nothing connects. Calls never overlap: the next one
 * is scheduled only once the previous settles, and refresh() is a no-op
 * while one is in flight. Hidden windows pause; becoming visible calls at
 * once. Results for a previous key are never shown.
 */
export function usePolledCall<T>(key: string | null, fetch: (key: string) => Promise<T>, intervalMs: number): Polled<T> {
  const visible = useDocumentVisible()
  const [state, setState] = useState<{ key: string | null; data: T | null; error: SparError | null }>({
    key: null,
    data: null,
    error: null,
  })
  const [busy, setBusy] = useState(false)
  const fetchRef = useRef(fetch)
  // Declared before the polling effect, so it runs first on every commit.
  useEffect(() => {
    fetchRef.current = fetch
  }, [fetch])
  // One call at a time across runs; a new run waits for it (queued).
  const inFlight = useRef(false)
  const queued = useRef(false)
  const pollNow = useRef<((opts?: { queue?: boolean }) => void) | null>(null)

  useEffect(() => {
    if (key === null || !visible) return
    // Only this run applies results and schedules; cleanup ends it.
    let active = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = ({ queue = false } = {}) => {
      if (inFlight.current) {
        if (queue) queued.current = true
        return
      }
      clearTimeout(timer)
      inFlight.current = true
      setBusy(true)
      const settle = (apply: (prev: T | null) => { data: T | null; error: SparError | null }) => {
        inFlight.current = false
        setBusy(false)
        if (active) {
          setState((s) => ({ key, ...apply(s.key === key ? s.data : null) }))
          if (intervalMs > 0) timer = setTimeout(poll, intervalMs)
        }
        if (queued.current && pollNow.current) {
          queued.current = false
          pollNow.current()
        }
      }
      fetchRef.current(key).then(
        (data) => settle(() => ({ data, error: null })),
        (e: unknown) => settle((prev) => ({ data: prev, error: toSparError(e) })),
      )
    }
    pollNow.current = poll
    poll({ queue: true })
    return () => {
      active = false
      clearTimeout(timer)
      pollNow.current = null
      queued.current = false
    }
  }, [key, visible, intervalMs])

  const refresh = useCallback(() => pollNow.current?.(), [])
  const mine = state.key === key && key !== null
  return { data: mine ? state.data : null, error: mine ? state.error : null, busy: key !== null && busy, refresh }
}
