import { Lock } from 'lucide-react'
import { HEALTH_DOT_CLASS } from '@/features/clusters/health'
import { cn } from '@/lib/utils'
import type { ClusterInfo } from '@/transport/types'
import { clusterColor } from './color'

/** Seven spokes, like a ship's wheel; Spar's own drawing. */
const SPOKES = Array.from({ length: 7 }, (_, i) => {
  const a = (i * 2 * Math.PI) / 7 - Math.PI / 2
  return {
    x1: 12 + 3.2 * Math.cos(a),
    y1: 12 + 3.2 * Math.sin(a),
    x2: 12 + 9.5 * Math.cos(a),
    y2: 12 + 9.5 * Math.sin(a),
  }
})

/** WheelGlyph is a simple in-house helm-wheel drawn in currentColor. */
export function WheelGlyph({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" aria-hidden className={className} fill="none" stroke="currentColor">
      <circle cx="12" cy="12" r="7.5" strokeWidth="2" />
      <circle cx="12" cy="12" r="2.2" strokeWidth="1.8" />
      {SPOKES.map((s, i) => (
        <line key={i} {...s} strokeWidth="1.8" strokeLinecap="round" />
      ))}
    </svg>
  )
}

/** HealthDot shows a cluster's connection state (spec §6, Task 18). */
export function HealthDot({ info, className, testId }: { info: ClusterInfo; className?: string; testId?: string }) {
  return (
    <span
      data-testid={testId}
      aria-hidden
      className={cn('size-2 shrink-0 rounded-full', HEALTH_DOT_CLASS[info.state], className)}
    />
  )
}

interface ClusterAvatarProps {
  info: ClusterInfo
  /** Adds the avatar and lock test IDs (tree rows only). */
  withTestIds?: boolean
  /** Overlays the health dot on the avatar (hotbar), instead of the row's own. */
  overlayDot?: boolean
  className?: string
}

/**
 * ClusterAvatar (spec §6.3): a wheel tinted with the cluster's stable
 * colour, a red ring for production and a lock for read-only clusters.
 */
export function ClusterAvatar({ info, withTestIds, overlayDot, className }: ClusterAvatarProps) {
  const { id, tags } = info
  return (
    <span
      data-testid={withTestIds ? `avatar-${id}` : undefined}
      style={{ color: clusterColor(id, tags.color) }}
      className={cn(
        'relative flex size-6 shrink-0 items-center justify-center rounded-md',
        tags.production && 'ring-2 ring-production ring-offset-1 ring-offset-rail',
        info.invalid && 'opacity-50',
        className,
      )}
    >
      <WheelGlyph className="size-4.5" />
      {overlayDot && (
        <HealthDot info={info} className="absolute -right-0.5 -bottom-0.5 size-2.5 border-2 border-rail" />
      )}
      {tags.readOnly && (
        <Lock
          data-testid={withTestIds ? `readonly-${id}` : undefined}
          aria-hidden
          className="absolute -top-1.5 -right-1.5 size-3.5 rounded-full bg-rail p-0.5 text-muted-foreground"
        />
      )}
    </span>
  )
}
