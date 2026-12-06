import { useState, type KeyboardEvent, type MouseEvent, type PointerEvent } from 'react'
import { cn } from '@/lib/utils'

/** Pixels one arrow key press moves a splitter. */
export const SPLIT_STEP = 16

export interface SplitterProps {
  /** Accessible name, e.g. "Resize details". */
  label: string
  /**
   * The separator's own orientation (ARIA): 'vertical' sits between left
   * and right regions and resizes a width; 'horizontal' sits between top
   * and bottom regions and resizes a height.
   */
  orientation: 'vertical' | 'horizontal'
  /** The sized region is after the splitter (right or below): moving toward it shrinks it. */
  reverse?: boolean
  min: number
  max: number
  /** The current size; absent when the region has its natural size (see measure). */
  value?: number
  /** Reads the region's rendered size when `value` is absent. */
  measure?(): number
  onChange(px: number): void
  /** Enter toggles the region's collapsed state; absent means it cannot collapse. */
  onCollapse?(): void
  onDoubleClick?(e: MouseEvent<HTMLDivElement>): void
  className?: string
}

/**
 * Splitter is a drag handle with role="separator" (spec §6.7). Pointer drag
 * and the arrow keys (SPLIT_STEP px) resize, Home and End jump to max and
 * min, Enter collapses. Values are always clamped to [min, max].
 */
export function Splitter({
  label,
  orientation,
  reverse,
  min,
  max,
  value,
  measure,
  onChange,
  onCollapse,
  onDoubleClick,
  className,
}: SplitterProps) {
  const clamp = (px: number) => Math.round(Math.min(max, Math.max(min, px)))
  const sign = reverse ? -1 : 1
  const vertical = orientation === 'vertical'
  const current = () => value ?? measure?.() ?? min
  // A region at its natural size has no `value`; measure it on focus so
  // assistive tech still gets aria-valuenow.
  const [measured, setMeasured] = useState<number>()

  const onPointerDown = (e: PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return
    e.preventDefault()
    const el = e.currentTarget
    const start = vertical ? e.clientX : e.clientY
    const from = current()
    el.setPointerCapture(e.pointerId)
    const move = (ev: globalThis.PointerEvent) =>
      onChange(clamp(from + sign * ((vertical ? ev.clientX : ev.clientY) - start)))
    const up = () => {
      el.removeEventListener('pointermove', move)
      el.removeEventListener('pointerup', up)
      el.removeEventListener('pointercancel', up)
    }
    el.addEventListener('pointermove', move)
    el.addEventListener('pointerup', up)
    el.addEventListener('pointercancel', up)
  }

  const onKeyDown = (e: KeyboardEvent<HTMLDivElement>) => {
    const grow = vertical ? 'ArrowRight' : 'ArrowDown'
    const shrink = vertical ? 'ArrowLeft' : 'ArrowUp'
    let next: number | null = null
    if (e.key === grow) next = current() + sign * SPLIT_STEP
    else if (e.key === shrink) next = current() - sign * SPLIT_STEP
    else if (e.key === 'Home') next = max
    else if (e.key === 'End') next = min
    else if (e.key === 'Enter' && onCollapse) {
      e.preventDefault()
      onCollapse()
      return
    }
    if (next === null) return
    e.preventDefault()
    onChange(clamp(next))
  }

  return (
    <div
      role="separator"
      aria-label={label}
      aria-orientation={orientation}
      aria-valuemin={min}
      aria-valuemax={max}
      aria-valuenow={value ?? measured}
      tabIndex={0}
      onFocus={() => value === undefined && measure && setMeasured(Math.round(measure()))}
      onPointerDown={onPointerDown}
      onKeyDown={onKeyDown}
      onDoubleClick={onDoubleClick}
      className={cn(
        'shrink-0 touch-none outline-none hover:bg-ring/40 focus-visible:bg-ring/60',
        vertical ? 'w-1 cursor-col-resize' : 'h-1 cursor-row-resize',
        className,
      )}
    />
  )
}
