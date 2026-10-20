import { Lock } from 'lucide-react'
import { useStore } from 'zustand'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'
import type { ClusterInfo } from '@/transport/types'
import type { ClusterStore } from './clusterStore'
import { HEALTH_DOT_CLASS, monogram, shortName, STATE_LABEL } from './health'

interface ClusterRailProps {
  store: ClusterStore
  className?: string
}

/**
 * The left cluster rail (spec §6, §6.2): one monogram per kubeconfig
 * context with a health dot, a red ring for production clusters and a lock
 * for read-only ones. Clicking connects the cluster, adds it to the live
 * set and focuses it.
 */
export function ClusterRail({ store, className }: ClusterRailProps) {
  const clusters = useStore(store, (s) => s.clusters)
  const live = useStore(store, (s) => s.liveClusters)
  const focused = useStore(store, (s) => s.focusedCluster)
  const errors = useStore(store, (s) => s.connectErrors)
  const loadError = useStore(store, (s) => s.loadError)
  const activate = useStore(store, (s) => s.activate)

  return (
    <TooltipProvider delayDuration={300}>
      <nav
        aria-label="Clusters"
        className={cn('flex h-full w-14 shrink-0 flex-col border-r bg-rail', className)}
      >
        <ScrollArea className="min-h-0 flex-1">
          <ul className="flex flex-col items-center gap-2 px-2 py-2">
            {clusters.map((c) => (
              <li key={c.id}>
                <RailItem
                  info={c}
                  live={live.includes(c.id)}
                  focused={focused === c.id}
                  error={errors[c.id]?.message}
                  onActivate={() => void activate(c.id)}
                />
              </li>
            ))}
          </ul>
          {loadError && (
            <p role="alert" className="px-1 text-center text-[10px] text-destructive">
              {loadError.message}
            </p>
          )}
        </ScrollArea>
      </nav>
    </TooltipProvider>
  )
}

interface RailItemProps {
  info: ClusterInfo
  live: boolean
  focused: boolean
  error?: string
  onActivate: () => void
}

function RailItem({ info, live, focused, error, onActivate }: RailItemProps) {
  const { id, name, state, tags } = info
  const label = `${name} (${STATE_LABEL[state]}${tags.production ? ', production' : ''}${tags.readOnly ? ', read-only' : ''})`
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button
          type="button"
          data-testid={`cluster-${id}`}
          aria-label={label}
          aria-current={focused ? 'true' : undefined}
          data-live={live ? 'true' : undefined}
          onClick={onActivate}
          className={cn(
            'relative flex size-10 items-center justify-center rounded-lg text-xs font-semibold',
            'bg-sidebar-accent text-sidebar-accent-foreground transition-colors',
            'hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2',
            live && 'bg-primary/10',
            focused && 'bg-primary text-primary-foreground hover:bg-primary/90',
            tags.production && 'ring-2 ring-production ring-offset-1 ring-offset-rail',
            info.invalid && 'opacity-50',
          )}
        >
          <span aria-hidden>{monogram(name)}</span>
          <span
            data-testid={`health-dot-${id}`}
            aria-hidden
            className={cn(
              'absolute -right-0.5 -bottom-0.5 size-2.5 rounded-full border-2 border-rail',
              HEALTH_DOT_CLASS[state],
            )}
          />
          {tags.readOnly && (
            <Lock
              data-testid={`readonly-${id}`}
              aria-hidden
              className="absolute -top-1 -right-1 size-3.5 rounded-full bg-rail p-0.5 text-muted-foreground"
            />
          )}
        </button>
      </TooltipTrigger>
      <TooltipContent side="right" className="max-w-80">
        <div className="font-medium">{shortName(name)}</div>
        {shortName(name) !== name && <div className="break-all opacity-80">{name}</div>}
        <div className="opacity-80">{info.server}</div>
        <div>
          {STATE_LABEL[state]}
          {tags.production && ' · production'}
          {tags.readOnly && ' · read-only'}
        </div>
        {info.message && <div className="opacity-80">{info.message}</div>}
        {error && <div className="opacity-80">Connect failed: {error}</div>}
      </TooltipContent>
    </Tooltip>
  )
}
