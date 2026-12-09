import { ArrowRightLeft, FileText, SquareTerminal, X } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { chordBlocked, primaryChord } from '@/features/catalog/keyboard'
import { Splitter } from '@/features/layout/Splitter'
import { LogsPane } from '@/features/logs/LogsPane'
import { ForwardsPanel } from '@/features/portforward/ForwardsPanel'
import { usePortForwards } from '@/features/portforward/portForwardStore'
import { TerminalPane } from '@/features/terminal/TerminalPane'
import { cn } from '@/lib/utils'
import { MAX_DOCK_HEIGHT, MIN_DOCK_HEIGHT } from './dockStore'

/**
 * Dock is the bottom dock (spec §6.7): a tab strip of log and shell tabs
 * over the active pane, with a drag handle for its height. Inactive tabs
 * stay mounted (hidden) so terminals and scroll positions survive tab
 * switches. ⌘J toggles the dock from anywhere, including a terminal; ⌘W
 * closes the active tab when focus is inside the dock (not in an input).
 */
export function Dock() {
  const dock = useDockStore()
  const { tabs, active, open, height } = useStore(dock)
  const root = useRef<HTMLElement>(null)
  const forwards = usePortForwards((f) => f.forwards.length)
  // The forwards list covers the tab panes (kept mounted) while shown.
  const [showForwards, setShowForwards] = useState(false)

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (primaryChord(e, 'KeyJ')) {
        e.preventDefault()
        e.stopPropagation()
        dock.getState().toggle()
        return
      }
      if (primaryChord(e, 'KeyW') && e.target instanceof Node && root.current?.contains(e.target) && !chordBlocked(e)) {
        const s = dock.getState()
        if (!s.active) return
        // A live shell closes only from its close button: a stray ⌘W must not end a prod session.
        const cur = s.tabs.find((x) => x.id === s.active)
        if (cur?.kind === 'exec' && cur.status === 'live') return
        e.preventDefault()
        s.close(s.active)
      }
    }
    // Capture phase: xterm would otherwise swallow ⌘J.
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [dock])

  // Hidden, not unmounted: terminals and log views keep their state across ⌘J.
  return (
    <section
      ref={root}
      aria-label="Dock"
      data-region="dock"
      hidden={!open}
      className={cn('relative flex shrink-0 flex-col border-t bg-background', !open && 'hidden')}
      // The stored height may outgrow a smaller window; the workspace keeps room.
      style={{ height, maxHeight: '70%' }}
    >
      <Splitter
        label="Resize dock"
        orientation="horizontal"
        reverse
        min={MIN_DOCK_HEIGHT}
        max={MAX_DOCK_HEIGHT}
        value={height}
        onChange={(px) => dock.getState().setHeight(px)}
        onCollapse={() => dock.getState().setOpen(false)}
        className="absolute inset-x-0 -top-0.5 z-10"
      />
      <div className="flex h-8 shrink-0 items-center border-b">
        <div role="tablist" aria-label="Dock tabs" className="flex h-8 min-w-0 flex-1 items-center gap-0.5 overflow-x-auto px-1">
        {tabs.map((x) => {
          const Icon = x.kind === 'logs' ? FileText : SquareTerminal
          return (
            <div
              key={x.id}
              className={cn(
                'flex h-7 shrink-0 items-center rounded-t text-xs',
                x.id === active ? 'bg-accent text-foreground' : 'text-muted-foreground hover:bg-accent/50',
              )}
            >
              <button
                type="button"
                role="tab"
                aria-selected={x.id === active}
                className="flex items-center gap-1 px-2"
                title={`${x.cluster} · ${x.ref.namespace}/${x.title}`}
                onClick={() => {
                  setShowForwards(false)
                  dock.getState().setActive(x.id)
                }}
              >
                <Icon aria-hidden className="size-3.5" />
                <span className={cn(x.status === 'ended' && 'line-through decoration-muted-foreground/60')}>{x.title}</span>
              </button>
              <Button
                variant="ghost"
                size="icon-xs"
                className="mr-0.5 size-5"
                aria-label={`Close ${x.title}`}
                onClick={() => dock.getState().close(x.id)}
              >
                <X />
              </Button>
            </div>
          )
        })}
        </div>
        <Button
          size="xs"
          variant={showForwards ? 'secondary' : 'ghost'}
          className="mr-1 shrink-0"
          aria-pressed={showForwards}
          title="Port forwards"
          onClick={() => setShowForwards((v) => !v)}
        >
          <ArrowRightLeft aria-hidden />
          Forwards{forwards > 0 && <span className="tabular-nums">({forwards})</span>}
        </Button>
      </div>
      {showForwards && <ForwardsPanel />}
      {tabs.length === 0 ? (
        !showForwards && <p className="p-3 text-xs text-muted-foreground">Open Logs or Shell on a pod to start. ⌘J hides the dock.</p>
      ) : (
        tabs.map((x) => (
          <div key={x.id} role="tabpanel" hidden={showForwards || x.id !== active} className="flex min-h-0 flex-1 flex-col">
            {x.kind === 'logs' ? <LogsPane tab={x} /> : <TerminalPane tab={x} />}
          </div>
        ))
      )}
    </section>
  )
}
