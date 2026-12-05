import { cn } from '@/lib/utils'
import type { AppGroup, Workload } from './applications'

const HEALTH_DOT: Record<string, string> = {
  ok: 'bg-status-ok',
  warn: 'bg-status-warn',
  error: 'bg-status-error',
  pending: 'bg-status-pending',
}

/**
 * AppGroupCard renders one application of the Applications view. The view
 * memoises it: `group` keeps its identity while its members are unchanged,
 * and `onOpen` is stable, so a delta re-renders only the groups it touched.
 */
export function AppGroupCard({ group, onOpen }: { group: AppGroup; onOpen: (wl: Workload) => void }) {
  const label = group.namespace ? `${group.name} (${group.namespace})` : group.name
  return (
    <li
      aria-label={`${label} application, ${group.health}${group.unlabelled ? ', unlabelled' : ''}`}
      data-health={group.health}
      className="rounded-md border"
    >
      <div className="flex items-center gap-2 border-b px-3 py-1.5">
        <span aria-hidden className={cn('size-2 rounded-full', HEALTH_DOT[group.health])} />
        <h3 className={cn('text-sm font-medium', group.unlabelled && 'text-muted-foreground')}>{group.name}</h3>
        {group.namespace && <span className="text-xs text-muted-foreground">{group.namespace}</span>}
        {group.unlabelled && <span className="text-xs text-muted-foreground">no application label</span>}
        <span className="ml-auto text-xs text-muted-foreground tabular-nums">{group.workloads.length}</span>
      </div>
      <ul>
        {group.workloads.map((wl) => (
          <li key={wl.row.key}>
            <button
              type="button"
              onClick={() => onOpen(wl)}
              className="flex w-full items-center gap-2 px-3 py-1 text-left text-xs hover:bg-accent"
            >
              <span
                aria-hidden
                className={cn('size-1.5 shrink-0 rounded-full', HEALTH_DOT[wl.row.status] ?? 'bg-status-idle')}
              />
              <span className="truncate">{wl.row.name}</span>
              <span className="ml-auto shrink-0 text-muted-foreground">
                {wl.kind} · {wl.row.namespace}
              </span>
            </button>
          </li>
        ))}
      </ul>
    </li>
  )
}
