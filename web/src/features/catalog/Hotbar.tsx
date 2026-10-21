import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { useStore } from 'zustand'
import type { ClusterStore } from '@/features/clusters/clusterStore'
import { STATE_LABEL } from '@/features/clusters/health'
import { gpuFamilyTotals, useSummaryCache } from '@/features/overview/summaryCache'
import { cn } from '@/lib/utils'
import type { ClusterInfo } from '@/transport/types'
import { ClusterAvatar } from './ClusterAvatar'
import { chordBlocked, hotbarSlot, isMac } from './keyboard'
import { reorder } from './names'

/** Slots reachable with ⌥⌘1–⌥⌘9. */
const MAX_SHORTCUT = 9

const MOD = isMac ? '⌥⌘' : 'Ctrl+Alt+'

interface HotbarProps {
  store: ClusterStore
}

/**
 * Hotbar (spec §6.3): pinned clusters at the top of the catalog tree.
 * It is a toolbar with one tab stop (←/→/Home/End move focus). Drag (or
 * Alt+←/→) reorders, ⌥⌘1–⌥⌘9 (Ctrl+Alt elsewhere) focuses slot N, and every
 * change is persisted through SetHotbar. Pinned IDs whose cluster no longer exists
 * are hidden but kept.
 */
const gpuLine = (totals: string) => (totals ? `\nGPUs: ${totals}` : '')

export function Hotbar({ store }: HotbarProps) {
  const hotbar = useStore(store, (s) => s.hotbar)
  const clusters = useStore(store, (s) => s.clusters)
  const focused = useStore(store, (s) => s.focusedCluster)
  const hotbarError = useStore(store, (s) => s.hotbarError)
  // GPU totals per family from each cluster's last ClusterSummary; never fetched here.
  const summaries = useSummaryCache((s) => s.byCluster)
  const activate = useStore(store, (s) => s.activate)
  const setHotbar = useStore(store, (s) => s.setHotbar)

  const pinned = useMemo(() => {
    const byId = new Map(clusters.map((c) => [c.id, c]))
    return hotbar.map((id) => byId.get(id)).filter((c): c is ClusterInfo => c !== undefined)
  }, [hotbar, clusters])
  const visible = useMemo(() => pinned.map((c) => c.id), [pinned])

  const [active, setActive] = useState<string | null>(null)
  const tabStop = active && visible.includes(active) ? active : (visible[0] ?? null)
  const dragging = useRef<string | null>(null)
  const [over, setOver] = useState<string | null>(null)
  const slotRefs = useRef(new Map<string, HTMLButtonElement>())

  // ⌥⌘1–⌥⌘9 jumps to slot N, except while typing or in a dialog.
  useEffect(() => {
    const onKey = (e: globalThis.KeyboardEvent) => {
      const n = hotbarSlot(e)
      if (n === null || chordBlocked(e)) return
      const id = visible[n - 1]
      if (!id) return
      e.preventDefault()
      void activate(id)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [visible, activate])

  const focusSlot = (id: string | undefined) => {
    if (!id) return
    setActive(id)
    slotRefs.current.get(id)?.focus()
  }

  const move = (from: string, to: string) => {
    if (from === to) return
    void setHotbar(reorder(hotbar, visible, from, to))
  }

  const onSlotKey = (e: KeyboardEvent<HTMLButtonElement>, id: string) => {
    const i = visible.indexOf(id)
    if (e.key === 'Home' || e.key === 'End') {
      e.preventDefault()
      focusSlot(e.key === 'Home' ? visible[0] : visible.at(-1))
      return
    }
    if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
    e.preventDefault()
    const j = e.key === 'ArrowLeft' ? i - 1 : i + 1
    if (j < 0 || j >= visible.length) return
    if (!e.altKey) {
      focusSlot(visible[j])
      return
    }
    move(id, visible[j])
    setActive(id)
    // Keep focus on the moved slot after React re-renders.
    queueMicrotask(() => slotRefs.current.get(id)?.focus())
  }

  return (
    <div className="border-b px-2 py-1.5">
      <div
        role="toolbar"
        aria-label="Hotbar"
        aria-orientation="horizontal"
        className="flex min-h-7 flex-wrap items-center gap-1"
      >
        {pinned.length === 0 && (
          <span className="text-[11px] text-muted-foreground">Pin clusters here for quick access</span>
        )}
        {pinned.map((c, i) => {
          const n = i + 1
          const shortcut = n <= MAX_SHORTCUT ? ` · ${MOD}${n}` : ''
          return (
            <button
              key={c.id}
              ref={(el) => {
                if (el) slotRefs.current.set(c.id, el)
                else slotRefs.current.delete(c.id)
              }}
              type="button"
              tabIndex={c.id === tabStop ? 0 : -1}
              onFocus={() => setActive(c.id)}
              draggable
              data-cluster={c.id}
              data-testid={`hotbar-${c.id}`}
              aria-label={`${c.name}, hotbar slot ${n}`}
              aria-current={focused === c.id ? 'true' : undefined}
              aria-keyshortcuts={n <= MAX_SHORTCUT ? `${isMac ? 'Meta' : 'Control'}+Alt+${n}` : undefined}
              title={`${c.name} (${STATE_LABEL[c.state]})${shortcut}${gpuLine(gpuFamilyTotals(summaries[c.id]))}\nDrag or Alt+←/→ to reorder`}
              onClick={() => void activate(c.id)}
              onKeyDown={(e) => onSlotKey(e, c.id)}
              onDragStart={(e) => {
                dragging.current = c.id
                e.dataTransfer?.setData('text/plain', c.id)
                if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
              }}
              onDragEnd={() => {
                dragging.current = null
                setOver(null)
              }}
              onDragOver={(e) => {
                if (!dragging.current) return
                e.preventDefault()
                if (over !== c.id) setOver(c.id)
              }}
              onDragLeave={() => setOver((o) => (o === c.id ? null : o))}
              onDrop={(e) => {
                e.preventDefault()
                const from = dragging.current
                dragging.current = null
                setOver(null)
                if (from) move(from, c.id)
              }}
              className={cn(
                'rounded-md p-0.5 transition-colors hover:bg-sidebar-accent',
                'focus-visible:outline-2 focus-visible:outline-offset-1',
                focused === c.id && 'bg-sidebar-accent',
                over === c.id && 'outline-2 outline-dashed outline-ring',
              )}
            >
              <ClusterAvatar info={c} overlayDot />
            </button>
          )
        })}
      </div>
      {hotbarError && (
        <p role="alert" className="mt-1 text-[10px] text-destructive">
          Hotbar: {hotbarError.message}
        </p>
      )}
    </div>
  )
}
