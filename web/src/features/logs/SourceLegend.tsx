import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import type { LogSource } from '@/features/dock/dockStore'
import { SourceDot } from './SourceDot'

const NOTES = { streaming: '', reconnecting: 'reconnecting', ended: 'ended', error: 'failed' } as const

/**
 * SourceLegend lists the sources of a multi-pod log tab in their colours.
 * Clicking one hides or shows its lines; it says when a source ended or
 * failed. Sources left out by the source cap are only counted.
 */
export function SourceLegend({
  sources,
  hidden,
  onToggle,
}: {
  sources: ReadonlyMap<string, LogSource>
  hidden: ReadonlySet<string>
  onToggle(source: string): void
}) {
  let skipped = 0
  const listed: ReactNode[] = []
  for (const [source, { state, error }] of sources) {
    if (state === 'skipped') {
      skipped++
      continue
    }
    listed.push(
      <button
        key={source}
        type="button"
        aria-pressed={!hidden.has(source)}
        title={error?.message ?? (hidden.has(source) ? 'Show' : 'Hide')}
        className={cn('flex items-center gap-1 rounded border px-1', hidden.has(source) && 'opacity-40')}
        onClick={() => onToggle(source)}
      >
        <SourceDot source={source} />
        {source}
        {NOTES[state] && <span className={cn('text-muted-foreground', state === 'error' && 'text-status-error')}>({NOTES[state]})</span>}
      </button>,
    )
  }
  return (
    <div role="group" aria-label="Log sources" className="flex max-h-20 shrink-0 flex-wrap items-center gap-1 overflow-auto border-b px-2 py-1 text-xs">
      {skipped > 0 && (
        <span role="status" className="text-status-warn">
          {skipped} {skipped === 1 ? 'source' : 'sources'} not shown: too many at once. Pick one container to narrow.
        </span>
      )}
      {sources.size === 0 && <span className="text-muted-foreground">Waiting for pods…</span>}
      {listed}
    </div>
  )
}
