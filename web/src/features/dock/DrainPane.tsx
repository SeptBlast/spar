import { useEffect, useReducer } from 'react'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useActionRequest } from '@/features/actions/actionStore'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { cn } from '@/lib/utils'
import { isCancelled, SparError } from '@/transport/transport'
import type { DockTab } from './dockStore'

/** The line that ends a successful drain. */
const DONE_LINE = 'drained'
const CORDONED = '(node stays cordoned)'

interface Outcome {
  text: string
  completed: boolean
  failed?: boolean
}

/**
 * The backend closes a session without an error both on success and when it
 * stops the drain (disconnect, read-only tag); only success ends "drained".
 */
function outcomeOf(tab: DockTab, lastLine: string | undefined): Outcome {
  if (tab.status === 'live' || tab.status === 'opening') return { text: 'Draining…', completed: false }
  const cancelled = tab.cancelled || (tab.error && isCancelled(new SparError(tab.error.code, tab.error.message)))
  if (cancelled) return { text: `Cancelled ${CORDONED}`, completed: false }
  if (tab.error) return { text: `Failed: ${tab.error.message} ${CORDONED}`, completed: false, failed: true }
  if (lastLine === DONE_LINE) return { text: 'Completed', completed: true }
  return { text: `Stopped (cluster disconnected or set read-only) ${CORDONED}`, completed: false }
}

/**
 * DrainPane shows a node drain's progress lines, with Cancel while it runs
 * and its outcome afterwards. A drain that did not complete offers Uncordon.
 */
export function DrainPane({ tab }: { tab: DockTab }) {
  const dock = useDockStore()
  const { readOnly } = useClusterGuards(tab.cluster)
  const [, bump] = useReducer((n: number) => n + 1, 0)
  useEffect(() => dock.getState().subscribeData(tab.id, bump), [dock, tab.id])
  const buffer = dock.getState().logs(tab.id)
  const lines = Array.from({ length: buffer.length }, (_, i) => buffer.atSeq(buffer.firstSeq + i)!)
  const outcome = outcomeOf(tab, lines.at(-1))

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-8 shrink-0 items-center gap-2 border-b px-2 text-xs text-muted-foreground">
        <span role="status" className={cn('break-words', outcome.failed && 'text-status-error')}>
          {outcome.text}
        </span>
        {tab.status === 'live' && (
          <Button variant="outline" size="xs" className="ml-auto" onClick={() => dock.getState().cancelSession(tab.id)}>
            Cancel drain
          </Button>
        )}
        {tab.status === 'ended' && !outcome.completed && !readOnly && (
          <Button
            variant="outline"
            size="xs"
            className="ml-auto"
            onClick={() => useActionRequest.getState().open('uncordon', [tab.ref])}
          >
            Uncordon
          </Button>
        )}
      </div>
      <div role="log" aria-label={`Drain of ${tab.ref.name}`} className="min-h-0 flex-1 overflow-auto p-2 font-mono text-xs">
        {lines.map((line, i) => (
          <div key={buffer.firstSeq + i} className="break-all whitespace-pre-wrap">
            {line}
          </div>
        ))}
      </div>
    </div>
  )
}
