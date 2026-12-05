import { useCallback, useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { toSparError } from '@/transport/transport'
import type { EventItem, ObjectRef } from '@/transport/types'

export interface ObjectEvents {
  /** Null until the first load. */
  items: EventItem[] | null
  error: string | null
  reload(): void
}

/**
 * useObjectEvents loads the core/v1 Events about an object, newest first
 * (the backend sorts them), when mounted and on reload. It never connects:
 * nothing loads while the cluster is not usable.
 */
export function useObjectEvents(objRef: ObjectRef): ObjectEvents {
  const transport = useTransport()
  const [items, setItems] = useState<EventItem[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const usable = useClusterUsable(objRef.cluster)

  const load = useCallback(() => {
    let live = true
    if (!usable) return () => {}
    transport.call('Events', objRef).then(
      (list) => {
        if (!live) return
        setItems(list ?? [])
        setError(null)
      },
      (e: unknown) => live && setError(toSparError(e).message),
    )
    return () => {
      live = false
    }
  }, [transport, objRef, usable])

  useEffect(() => load(), [load])
  return { items, error, reload: load }
}
