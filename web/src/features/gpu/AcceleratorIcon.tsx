import { cn } from '@/lib/utils'
import type { Accelerator } from '@/transport/types'
import { acceleratorLabel, familyBadge, vendorTint } from './familyTokens'

interface AcceleratorIconProps {
  accelerator: Pick<Accelerator, 'vendor' | 'family' | 'product' | 'mig'>
  /** Glyph size in px (default 14). */
  size?: number
  /** Show the family badge next to the glyph (default true). */
  badge?: boolean
  className?: string
}

/**
 * AcceleratorIcon is Spar's own accelerator glyph (spec §6.1): a chip with
 * pins, tinted by vendor through the `--accel-<vendor>` theme token, with
 * the family as a short badge and a `MIG` corner mark on MIG nodes. It is
 * drawn here; no vendor logos are used (ADR 0001/0007).
 */
export function AcceleratorIcon({ accelerator, size = 14, badge = true, className }: AcceleratorIconProps) {
  const label = acceleratorLabel(accelerator)
  return (
    <span
      role="img"
      aria-label={label}
      title={label}
      data-testid="accelerator-icon"
      data-vendor={accelerator.vendor}
      className={cn('inline-flex shrink-0 items-center gap-1 align-middle', className)}
      style={{ color: vendorTint(accelerator.vendor) }}
    >
      <span className="relative inline-flex">
        <ChipGlyph size={size} />
        {accelerator.mig && (
          <span
            data-testid="mig-mark"
            aria-hidden
            className="absolute -top-1.5 -right-2 rounded-sm bg-background px-px text-[7px] leading-none font-bold"
          >
            MIG
          </span>
        )}
      </span>
      {badge && (
        <span
          data-testid="accelerator-badge"
          aria-hidden
          className="rounded-sm border border-current px-1 text-[10px] leading-3.5 font-semibold"
        >
          {familyBadge(accelerator)}
        </span>
      )}
    </span>
  )
}

/** A square die on a package with three pins per side, in currentColor. */
function ChipGlyph({ size }: { size: number }) {
  const pins = [7, 12, 17]
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden focusable="false" fill="none" stroke="currentColor">
      <rect x="5" y="5" width="14" height="14" rx="2" strokeWidth="2" />
      <rect x="9" y="9" width="6" height="6" rx="1" fill="currentColor" stroke="none" />
      <g strokeWidth="1.75" strokeLinecap="round">
        {pins.map((p) => (
          <g key={p}>
            <line x1={p} y1="1.5" x2={p} y2="4" />
            <line x1={p} y1="20" x2={p} y2="22.5" />
            <line x1="1.5" y1={p} x2="4" y2={p} />
            <line x1="20" y1={p} x2="22.5" y2={p} />
          </g>
        ))}
      </g>
    </svg>
  )
}
