import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from 'react'
import { toSparError, type SparError } from '@/transport/transport'

function subscribeVisibility(cb: () => void) {
  document.addEventListener('visibilitychange', cb)
  return () => document.removeEventListener('visibilitychange', cb)
}

/** useDocumentVisible is true while the window is not hidden. */
function useDocumentVisible(): boolean {
  return useSyncExternalStore(
    subscribeVisibility,
    () => document.visibilityState !== 'hidden',
    () => true,
  )
}

/**
 * haltsPolling: errors after which a call is not repeated on a timer. Asking
 * again could run a credential plugin without a user action.
 *
 * The Nodes table's GPU Util column (useTableGpus) does retry `unreachable`:
 * there it is Prometheus that did not answer, on a cluster that is still
 * connected (one that is not leaves the polled set), and halting would lose the
 * column for good after one slow query. `auth_expired` halts it too.
 */
export function haltsPolling(e: SparError): boolean {
  return e.code === 'auth_expired' || e.code === 'unreachable'
}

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
 * `key` is non-null and the window is visible. Pass a null key for a cluster
 * that is not usable: nothing is called and nothing connects. Calls for one
 * key never overlap: the next one is scheduled only once the previous
 * settles, and refresh() is a no-op while one is in flight; a hung call does
 * not delay another key. Hidden windows pause; becoming visible calls at
 * once. After an error that haltsPolling, only refresh() or a key change
 * (the cluster leaving ready and returning) calls again. Results for a
 * previous key are never shown.
 */
export function usePolledCall<T>(key: string | null, fetch: (key: string) => Promise<T>, intervalMs: number): Polled<T> {
  const visible = useDocumentVisible()
  const [state, setState] = useState<{ key: string | null; data: T | null; error: SparError | null }>({
    key: null,
    data: null,
    error: null,
  })
  const [flying, setFlying] = useState<ReadonlySet<string>>(new Set())
  const fetchRef = useRef(fetch)
  // Declared before the polling effect, so it runs first on every commit.
  useEffect(() => {
    fetchRef.current = fetch
  }, [fetch])
  // One call per key across runs; a new run for a key in flight is queued.
  const inFlight = useRef(new Set<string>())
  const queued = useRef<string | null>(null)
  const halted = useRef<string | null>(null)
  const pollNow = useRef<((opts?: { queue?: boolean }) => void) | null>(null)

  useEffect(() => {
    if (halted.current !== key) halted.current = null
    if (key === null || !visible) return
    // Only this run applies results and schedules; cleanup ends it.
    let active = true
    let timer: ReturnType<typeof setTimeout> | undefined
    const poll = ({ queue = false } = {}) => {
      if (inFlight.current.has(key)) {
        if (queue) queued.current = key
        return
      }
      clearTimeout(timer)
      halted.current = null
      inFlight.current.add(key)
      setFlying(new Set(inFlight.current))
      const settle = (apply: (prev: T | null) => { data: T | null; error: SparError | null }, halt = false) => {
        inFlight.current.delete(key)
        setFlying(new Set(inFlight.current))
        const waiting = queued.current === key
        if (waiting) queued.current = null
        if (halt && (active || waiting)) halted.current = key
        if (active) {
          setState((s) => ({ key, ...apply(s.key === key ? s.data : null) }))
          if (intervalMs > 0 && !halt) timer = setTimeout(poll, intervalMs)
        }
        if (waiting && !halt) pollNow.current?.()
      }
      fetchRef.current(key).then(
        (data) => settle(() => ({ data, error: null })),
        (e: unknown) => {
          const error = toSparError(e)
          settle((prev) => ({ data: prev, error }), haltsPolling(error))
        },
      )
    }
    pollNow.current = poll
    // A window coming back is not a reason to retry a halted call.
    if (halted.current !== key) poll({ queue: true })
    return () => {
      active = false
      clearTimeout(timer)
      pollNow.current = null
      queued.current = null
    }
  }, [key, visible, intervalMs])

  const refresh = useCallback(() => pollNow.current?.(), [])
  const mine = state.key === key && key !== null
  return { data: mine ? state.data : null, error: mine ? state.error : null, busy: key !== null && flying.has(key), refresh }
}
