import { RefreshCw } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { formatAge, useNow } from '@/lib/age'
import { cn } from '@/lib/utils'
import type { ObjectRef } from '@/transport/types'
import { useObjectEvents, type ObjectEvents } from './useObjectEvents'

/** EventList renders events as React text, newest first. */
export function EventList({ items, error }: Pick<ObjectEvents, 'items' | 'error'>) {
  const now = useNow()
  return (
    <>
      {error && (
        <p role="alert" className="text-status-error">
          {error}
        </p>
      )}
      {items !== null && items.length === 0 && !error && <p className="text-muted-foreground">No events found</p>}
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
    </>
  )
}

/**
 * EventsTab lists the core/v1 Events about an object, newest first. It
 * loads when shown and on Refresh.
 */
export function EventsTab({ objRef }: { objRef: ObjectRef }) {
  const { items, error, reload } = useObjectEvents(objRef)
  return (
    <div className="grid gap-2 p-3 text-xs">
      <div className="flex items-center">
        <span className="text-muted-foreground">
          {items === null ? 'Loading events…' : `${items.length} ${items.length === 1 ? 'event' : 'events'}`}
        </span>
        <Button variant="ghost" size="icon-xs" className="ml-auto" aria-label="Refresh events" onClick={() => reload()}>
          <RefreshCw />
        </Button>
      </div>
      <EventList items={items} error={error} />
    </div>
  )
}
