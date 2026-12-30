import { useEffect, useReducer } from 'react'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import type { DockTab } from './dockStore'

/** The line that ends a successful Helm action. */
const DONE_LINE = 'done'

function outcomeOf(tab: DockTab, lastLine: string | undefined) {
  if (tab.status === 'live' || tab.status === 'opening') return { text: tab.cancelled ? 'Stopping…' : 'Running…', failed: false }
  if (tab.error) return { text: `Failed: ${tab.error.message}`, failed: true }
  // Stop may come too late: the backend's answer is what happened.
  if (lastLine === DONE_LINE) return { text: 'Completed', failed: false }
  if (tab.cancelled) return { text: 'Cancelled. Check the release history.', failed: false }
  return { text: 'Stopped (cluster disconnected or set read-only). Check the release history.', failed: false }
}

/** HelmPane shows the progress and outcome of an install, upgrade, rollback or uninstall. */
export function HelmPane({ tab }: { tab: DockTab }) {
  const dock = useDockStore()
  const [, bump] = useReducer((n: number) => n + 1, 0)
  useEffect(() => dock.getState().subscribeData(tab.id, bump), [dock, tab.id])
  const buffer = dock.getState().logs(tab.id)
  const lines = Array.from({ length: buffer.length }, (_, i) => buffer.atSeq(buffer.firstSeq + i)!)
  const outcome = outcomeOf(tab, lines.at(-1))
  // The automatic undo of a failed action has a Stop of its own.
  const undoing = lines.some((l) => l.startsWith('rolling back to') || l.startsWith('uninstalling the failed'))
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-8 shrink-0 items-center gap-2 border-b px-2 text-xs text-muted-foreground">
        <span role="status" className={cn('break-words', outcome.failed && 'text-status-error')}>
          {outcome.text}
        </span>
        {tab.status === 'live' && (
          <Button
            variant="outline"
            size="xs"
            className="ml-auto"
            disabled={tab.cancelled && !undoing}
            onClick={() => dock.getState().cancelSession(tab.id)}
          >
            {undoing ? 'Stop rollback' : 'Stop'}
          </Button>
        )}
      </div>
      <div role="log" aria-label={tab.title} className="min-h-0 flex-1 overflow-auto p-2 font-mono text-xs">
        {lines.map((line, i) => (
          <div key={buffer.firstSeq + i} className="break-all whitespace-pre-wrap">
            {line}
          </div>
        ))}
      </div>
    </div>
  )
}
