import { useEffect, useRef, useState } from 'react'
import { errorText } from '@/features/actions/actionText'

export interface Loaded<T> {
  data: T | null
  error: string | null
  loading: boolean
}

/**
 * useHelmCall runs `load` when `key` changes and drops answers that arrive
 * too late. A null `load` does nothing. The previous data stays while the
 * same view loads again.
 */
export function useHelmCall<T>(load: (() => Promise<T>) | null, key: unknown[]): Loaded<T> {
  const current = JSON.stringify([!!load, ...key])
  const latest = useRef(load)
  const [state, setState] = useState<{ data: T | null; error: string | null; key: string }>({
    data: null,
    error: null,
    key: '',
  })
  useEffect(() => {
    latest.current = load
  })
  useEffect(() => {
    let live = true
    latest.current?.().then(
      (data) => live && setState({ data, error: null, key: current }),
      (e: unknown) => live && setState({ data: null, error: errorText(e), key: current }),
    )
    return () => {
      live = false
    }
  }, [current])
  return { data: state.data, error: state.error, loading: !!load && state.key !== current }
}
