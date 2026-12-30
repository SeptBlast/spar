import { ArrowDownToLine, Bug, Cable, FileText, Logs, Package, ShieldAlert, SquareTerminal, X } from 'lucide-react'
import { useEffect, useRef } from 'react'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { chordBlocked, primaryChord } from '@/features/catalog/keyboard'
import { PortForwardsPane } from '@/features/forwards/PortForwardsPane'
import { Splitter } from '@/features/layout/Splitter'
import { LogsPane } from '@/features/logs/LogsPane'
import { TerminalPane } from '@/features/terminal/TerminalPane'
import { cn } from '@/lib/utils'
import { DrainPane } from './DrainPane'
import { HelmPane } from './HelmPane'
import { FORWARDS_TAB, isTerminal, MAX_DOCK_HEIGHT, MIN_DOCK_HEIGHT } from './dockStore'

const ICONS = {
  logs: FileText,
  multilogs: Logs,
  exec: SquareTerminal,
  debug: Bug,
  nodeshell: ShieldAlert,
  drain: ArrowDownToLine,
  helm: Package,
}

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
        if (!s.active || s.active === FORWARDS_TAB) return
        // A live shell or drain closes only from its close button: a stray ⌘W must not end it.
        const cur = s.tabs.find((x) => x.id === s.active)
        if (cur && cur.kind !== 'logs' && cur.kind !== 'multilogs' && cur.status === 'live') return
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
      <div role="tablist" aria-label="Dock tabs" className="flex h-8 shrink-0 items-center gap-0.5 overflow-x-auto border-b px-1">
        <button
          type="button"
          role="tab"
          aria-selected={active === FORWARDS_TAB}
          className={cn(
            'flex h-7 shrink-0 items-center gap-1 rounded-t px-2 text-xs',
            active === FORWARDS_TAB ? 'bg-accent text-foreground' : 'text-muted-foreground hover:bg-accent/50',
          )}
          onClick={() => dock.getState().setActive(FORWARDS_TAB)}
        >
          <Cable aria-hidden className="size-3.5" />
          Port forwards
        </button>
        {tabs.map((x) => {
          const Icon = ICONS[x.kind]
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
                title={`${x.cluster} · ${x.ref.namespace ? `${x.ref.namespace}/` : ''}${x.title}`}
                onClick={() => dock.getState().setActive(x.id)}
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
      {active === FORWARDS_TAB && (
        <div role="tabpanel" className="flex min-h-0 flex-1 flex-col">
          <PortForwardsPane />
        </div>
      )}
      {tabs.length === 0 && active !== FORWARDS_TAB && (
        <p className="p-3 text-xs text-muted-foreground">Open Logs or Shell on a pod to start. ⌘J hides the dock.</p>
      )}
      {tabs.map((x) => (
        <div key={x.id} role="tabpanel" hidden={x.id !== active} className="flex min-h-0 flex-1 flex-col">
          {x.kind === 'drain' ? <DrainPane tab={x} /> : x.kind === 'helm' ? <HelmPane tab={x} /> : isTerminal(x.kind) ? <TerminalPane tab={x} /> : <LogsPane tab={x} />}
        </div>
      ))}
    </section>
  )
}
