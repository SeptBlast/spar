import { RefreshCw } from 'lucide-react'
import { useCallback, useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { formatAge, useNow } from '@/lib/age'
import { cn } from '@/lib/utils'
import { toSparError } from '@/transport/transport'
import type { EventItem, ObjectRef } from '@/transport/types'

/**
 * EventsTab lists the core/v1 Events about an object, newest first (the
 * backend sorts them). It loads when shown and on Refresh.
 */
export function EventsTab({ objRef }: { objRef: ObjectRef }) {
  const transport = useTransport()
  const now = useNow()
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

  return (
    <div className="grid gap-2 p-3 text-xs">
      <div className="flex items-center">
        <span className="text-muted-foreground">
          {items === null ? 'Loading events…' : `${items.length} ${items.length === 1 ? 'event' : 'events'}`}
        </span>
        <Button variant="ghost" size="icon-xs" className="ml-auto" aria-label="Refresh events" onClick={() => load()}>
          <RefreshCw />
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-status-error">
          {error}
        </p>
      )}
      <ul className="grid gap-2">
        {(items ?? []).map((e, i) => (
          <li key={`${e.lastSeen}-${e.reason}-${i}`} className="grid gap-0.5 border-b border-border/50 pb-2">
            <div className="flex items-center gap-2">
              <span className={cn('font-medium', e.type === 'Warning' ? 'text-status-warn' : 'text-status-ok')}>
                {e.type}
              </span>
              <span className="font-medium">{e.reason}</span>
              {e.count > 1 && <span className="text-muted-foreground">×{e.count}</span>}
              <span className="ml-auto text-muted-foreground" title={e.lastSeen}>
                {e.lastSeen ? formatAge(new Date(e.lastSeen), new Date(now)) : ''}
              </span>
            </div>
            <p className="break-words">{e.message}</p>
            {e.source && <p className="text-muted-foreground">{e.source}</p>}
          </li>
        ))}
      </ul>
    </div>
  )
}
