import { collator } from '@/lib/collate'
import { cn } from '@/lib/utils'
import type { Row } from '@/transport/types'
import { FAMILY, type GpuFilter } from './gpuFilter'

interface GpuFilterChipsProps {
  /** Every row of the table, before filtering. */
  rows: Row[]
  value: GpuFilter | undefined
  onChange(next: GpuFilter): void
}

/**
 * GpuFilterChips is the node table's chip row: All nodes · GPU nodes · one
 * chip per accelerator family present, each with its node count. It renders
 * nothing when no node has an accelerator and no filter is set.
 */
export function GpuFilterChips({ rows, value, onChange }: GpuFilterChipsProps) {
  const current = value ?? ''
  const families = new Map<string, number>()
  let gpu = 0
  for (const r of rows) {
    if (!r.accelerator) continue
    gpu++
    families.set(r.accelerator.family, (families.get(r.accelerator.family) ?? 0) + 1)
  }
  // An active family with no rows left stays visible so it can be cleared.
  if (current.startsWith(FAMILY) && !families.has(current.slice(FAMILY.length))) families.set(current.slice(FAMILY.length), 0)
  if (gpu === 0 && current === '') return null

  const chips: { id: GpuFilter; label: string; count: number }[] = [
    { id: '', label: 'All nodes', count: rows.length },
    { id: 'gpu', label: 'GPU nodes', count: gpu },
    ...[...families.entries()]
      .sort(([a], [b]) => collator.compare(a, b))
      .map(([f, n]) => ({ id: `${FAMILY}${f}`, label: f, count: n })),
  ]
  return (
    <div role="group" aria-label="GPU filter" className="flex shrink-0 flex-wrap items-center gap-1 border-b px-2 py-1">
      {chips.map((c) => {
        const on = c.id === current
        return (
          <button
            key={c.id || 'all'}
            type="button"
            data-chip={c.id || 'all'}
            aria-pressed={on}
            onClick={() => onChange(c.id)}
            className={cn(
              'inline-flex h-5 items-center gap-1 rounded-full border px-2 text-[11px]',
              on ? 'border-primary bg-primary text-primary-foreground' : 'text-muted-foreground hover:bg-accent hover:text-foreground',
            )}
          >
            {c.label}
            <span className="tabular-nums opacity-80">{c.count}</span>
          </button>
        )
      })}
    </div>
  )
}
