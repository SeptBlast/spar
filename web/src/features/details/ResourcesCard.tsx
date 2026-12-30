import { usageLevel, type UsageLevel } from '@/features/gpu/familyTokens'
import { formatQuantity } from '@/lib/quantity'
import { cn } from '@/lib/utils'
import type { ResourceLine, ResourceSummary } from '@/transport/types'
import { BASE_ORDER, MIG_PREFIX, resourceLabel } from './resourceLabel'

/** Base resources first in spec order, then accelerators by name. */
function ordered(lines: ResourceLine[]): ResourceLine[] {
  const rank = (n: string) => {
    const i = BASE_ORDER.indexOf(n)
    return i < 0 ? BASE_ORDER.length : i
  }
  return [...lines].sort((a, b) => rank(a.name) - rank(b.name) || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0))
}

const LEVEL_TEXT = { ok: 'text-usage-ok', warn: 'text-usage-warn', high: 'text-usage-high' } as const
const LEVEL_BG = { ok: 'bg-usage-ok', warn: 'bg-usage-warn', high: 'bg-usage-high' } as const

/**
 * UsageBar draws a fraction, by default requested/allocatable: green under
 * 70%, amber 70–90%, red above. `what` completes the accessible name and
 * `levelOf` changes the thresholds.
 */
export function UsageBar({
  fraction,
  label,
  what = 'requested',
  levelOf = usageLevel,
}: {
  fraction: number
  label: string
  what?: string
  levelOf?: (fraction: number) => UsageLevel
}) {
  const f = Math.min(1, Math.max(0, Number.isFinite(fraction) ? fraction : 0))
  const pct = Math.round(f * 100)
  const level = levelOf(f)
  return (
    <div className="flex items-center gap-1.5">
      <div
        role="progressbar"
        aria-label={`${label} ${what}`}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={pct}
        data-level={level}
        className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-muted"
      >
        <div className={cn('h-full rounded-full', LEVEL_BG[level])} style={{ width: `${pct}%` }} />
      </div>
      <span className={cn('w-8 text-right tabular-nums', LEVEL_TEXT[level])}>{pct}%</span>
    </div>
  )
}

interface ResourcesCardProps {
  summary: ResourceSummary
  /**
   * `node` (default) shows Capacity, Allocatable, Requested, Limits and a
   * usage bar; `pod` shows the pod's Requested and Limits only.
   */
  mode?: 'node' | 'pod'
}

/**
 * ResourcesCard is the Resources table of node and pod details and the
 * cluster totals (spec §6.1): CPU, Memory, Ephemeral storage, Pods (nodes
 * only), then one row per accelerator resource, each MIG profile on its own
 * row with its unit. The usage bar comes from requestedFraction.
 */
export function ResourcesCard({ summary, mode = 'node' }: ResourcesCardProps) {
  const lines = ordered(summary.lines ?? []).filter((l) => mode === 'node' || l.name !== 'pods')
  if (lines.length === 0) return <p className="text-xs text-muted-foreground">No resources reported.</p>
  const node = mode === 'node'
  const headers = node ? ['Resource', 'Capacity', 'Allocatable', 'Requested', 'Limits', 'Usage'] : ['Resource', 'Requested', 'Limits']
  return (
    <table aria-label="Resources" className="w-full text-xs">
      <thead>
        <tr className="border-b text-left text-muted-foreground">
          {headers.map((h, i) => (
            <th key={h} className={cn('py-1 pr-2 font-medium', i > 0 && i < 5 && 'text-right')}>
              {h}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {lines.map((l) => {
          const label = resourceLabel(l.name)
          const unit = l.unit || (l.name.startsWith(MIG_PREFIX) ? 'slices' : '')
          const fmt = (q: string) => formatQuantity(l.name, q)
          const values = node ? [l.capacity, l.allocatable, l.requested, l.limits] : [l.requested, l.limits]
          return (
            <tr key={l.name} data-testid="resource-line" className="border-b border-border/50">
              <td className="py-1 pr-2">
                <span className={cn(l.name.includes('/') && 'font-semibold')}>{label}</span>
                {unit && <span className="ml-1 text-muted-foreground">{unit}</span>}
              </td>
              {values.map((v, i) => {
                const unbounded = l.limitUnbounded && i === values.length - 1
                return (
                  <td
                    key={i}
                    className="py-1 pr-2 text-right tabular-nums"
                    title={unbounded ? 'Unbounded: a container sets no limit' : undefined}
                  >
                    {unbounded ? '—' : fmt(v)}
                  </td>
                )
              })}
              {node && (
                <td className="py-1">
                  <UsageBar fraction={l.requestedFraction} label={label} />
                </td>
              )}
            </tr>
          )
        })}
      </tbody>
    </table>
  )
}
