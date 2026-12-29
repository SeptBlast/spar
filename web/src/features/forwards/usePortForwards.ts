import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { toSparError } from '@/transport/transport'
import type { PortForward, SavedForward } from '@/transport/types'
import { useSavedRevision } from './forwardStore'

export interface PortForwards {
  forwards: PortForward[]
  saved: SavedForward[]
  /** Why a list could not be read. */
  error: string | null
}

/**
 * usePortForwards is the running forwards, kept current by port-forward
 * events, and the saved ones. Reading them contacts no cluster.
 */
export function usePortForwards(): PortForwards {
  const transport = useTransport()
  const revision = useSavedRevision((s) => s.revision)
  // A kubeconfig reload changes which cluster a saved forward belongs to; it
  // is bound by file and context name, which can change under the same ID.
  const bindings = useStore(useClusterStore(), (s) => JSON.stringify(s.clusters.map((c) => [c.id, c.file, c.name])))
  const [forwards, setForwards] = useState<PortForward[]>([])
  const [saved, setSaved] = useState<SavedForward[]>([])
  const [error, setError] = useState<string | null>(null)
  const [savedError, setSavedError] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    // Forwards an event already reported: the list must not undo it.
    const seen = new Set<string>()
    const off = transport.onEvent((e) => {
      if (e.type !== 'port-forward') return
      const f = e.forward
      seen.add(f.id)
      setForwards((all) => {
        if (f.state === 'stopped') return all.filter((x) => x.id !== f.id)
        return all.some((x) => x.id === f.id) ? all.map((x) => (x.id === f.id ? f : x)) : [...all, f]
      })
    })
    transport.call('ListPortForwards').then(
      (list) => {
        if (!cancelled) setForwards((now) => [...(list ?? []).filter((f) => !seen.has(f.id)), ...now])
      },
      (e: unknown) => !cancelled && setError(toSparError(e).message),
    )
    return () => {
      cancelled = true
      off()
      setForwards([])
    }
  }, [transport])

  useEffect(() => {
    let cancelled = false
    transport.call('ListSavedForwards').then(
      (list) => {
        if (cancelled) return
        setSaved(list ?? [])
        setSavedError(null)
      },
      (e: unknown) => !cancelled && setSavedError(toSparError(e).message),
    )
    return () => {
      cancelled = true
    }
  }, [transport, revision, bindings])

  return { forwards, saved, error: error ?? savedError }
}
