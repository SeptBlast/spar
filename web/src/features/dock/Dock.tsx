import { FileText, SquareTerminal, X } from 'lucide-react'
import { useEffect, useRef, type KeyboardEvent as ReactKeyboardEvent, type PointerEvent } from 'react'
import { useStore } from 'zustand'
import { useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { chordBlocked, isMac } from '@/features/catalog/keyboard'
import { LogsPane } from '@/features/logs/LogsPane'
import { TerminalPane } from '@/features/terminal/TerminalPane'
import { cn } from '@/lib/utils'

/** ⌘<key> on macOS, Ctrl+<key> elsewhere; no other modifiers. */
function primaryChord(e: KeyboardEvent, code: string): boolean {
  const primary = isMac ? e.metaKey && !e.ctrlKey : e.ctrlKey && !e.metaKey
  return primary && !e.altKey && !e.shiftKey && e.code === code
}

const RESIZE_STEP = 16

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
        if (!s.active) return
        e.preventDefault()
        s.close(s.active)
      }
    }
    // Capture phase: xterm would otherwise swallow ⌘J.
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [dock])

  if (!open) return null

  const startResize = (e: PointerEvent<HTMLDivElement>) => {
    const startY = e.clientY
    const startH = height
    const el = e.currentTarget
    el.setPointerCapture(e.pointerId)
    const move = (ev: globalThis.PointerEvent) => dock.getState().setHeight(startH + startY - ev.clientY)
    const up = () => {
      el.removeEventListener('pointermove', move)
      el.removeEventListener('pointerup', up)
    }
    el.addEventListener('pointermove', move)
    el.addEventListener('pointerup', up)
  }
  const keyResize = (e: ReactKeyboardEvent) => {
    if (e.key === 'ArrowUp') dock.getState().setHeight(height + RESIZE_STEP)
    else if (e.key === 'ArrowDown') dock.getState().setHeight(height - RESIZE_STEP)
    else return
    e.preventDefault()
  }

  return (
    <section
      ref={root}
      aria-label="Dock"
      data-region="dock"
      className="relative flex shrink-0 flex-col border-t bg-background"
      style={{ height }}
    >
      <div
        role="separator"
        aria-label="Resize dock"
        aria-orientation="horizontal"
        aria-valuenow={height}
        tabIndex={0}
        onPointerDown={startResize}
        onKeyDown={keyResize}
        className="absolute inset-x-0 -top-1 z-10 h-2 cursor-row-resize focus-visible:bg-ring/50"
      />
      <div role="tablist" aria-label="Dock tabs" className="flex h-8 shrink-0 items-center gap-0.5 overflow-x-auto border-b px-1">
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
      {tabs.length === 0 ? (
        <p className="p-3 text-xs text-muted-foreground">Open Logs or Shell on a pod to start. ⌘J hides the dock.</p>
      ) : (
        tabs.map((x) => (
          <div key={x.id} role="tabpanel" hidden={x.id !== active} className="flex min-h-0 flex-1 flex-col">
            {x.kind === 'logs' ? <LogsPane tab={x} /> : <TerminalPane tab={x} />}
          </div>
        ))
      )}
    </section>
  )
}
