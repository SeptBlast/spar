import { CircleAlert, CircleCheck, CircleDashed, CircleX, type LucideIcon } from 'lucide-react'
import { useMemo, type ReactNode } from 'react'
import { PODS_GVR } from '@/features/resources/links'
import { useSubscription } from '@/features/resources/useSubscription'
import { cn } from '@/lib/utils'
import type { ObjectRef, Query } from '@/transport/types'
import { useNow } from '@/lib/age'
import { list, record, str } from '../fields'
import { replicaTone } from './kitFormat'
import { Collapsible } from './Collapsible'
import { ContainerSection } from './ContainerSection'
import { count } from './podFormat'

/** Shared building blocks of the kind-specific overviews (spec §6.6). */

export type Tone = 'ok' | 'warn' | 'error' | 'idle' | 'info'

// Literal class names: Tailwind only generates classes it can see in source.
const BADGE_CLASS: Record<Tone, string> = {
  ok: 'border-status-ok/40 bg-status-ok/10 text-status-ok',
  warn: 'border-status-warn/40 bg-status-warn/10 text-status-warn',
  error: 'border-status-error/40 bg-status-error/10 text-status-error',
  idle: 'border-border bg-muted/50 text-muted-foreground',
  info: 'border-primary/30 bg-primary/10 text-primary',
}
const TEXT_CLASS: Record<Tone, string> = {
  ok: 'text-status-ok',
  warn: 'text-status-warn',
  error: 'text-status-error',
  idle: 'text-muted-foreground',
  info: 'text-primary',
}
const FILL_CLASS: Record<Tone, string> = {
  ok: 'bg-status-ok',
  warn: 'bg-status-warn',
  error: 'bg-status-error',
  idle: 'bg-status-idle',
  info: 'bg-primary',
}
const TONE_ICON: Record<Tone, LucideIcon> = {
  ok: CircleCheck,
  warn: CircleAlert,
  error: CircleX,
  idle: CircleDashed,
  info: CircleDashed,
}

/** Section is a titled block of a detail overview. */
export function Section({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  return (
    <section aria-label={title} className={cn('grid gap-2', className)}>
      <h3 className="font-semibold tracking-wide text-muted-foreground uppercase">{title}</h3>
      {children}
    </section>
  )
}

/**
 * Badge is a short status with an icon; `title` explains it on hover. The
 * label is the accessible name, so the icon never carries meaning alone.
 */
export function Badge({ tone, label, title, icon }: { tone: Tone; label: string; title?: string; icon?: LucideIcon }) {
  const Icon = icon ?? TONE_ICON[tone]
  return (
    <span
      title={title ?? label}
      className={cn('inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-[11px] font-medium', BADGE_CLASS[tone])}
    >
      <Icon aria-hidden className="size-3" />
      {label}
    </span>
  )
}

/** Summary is the row of badges and stat tiles at the top of an overview. */
export function Summary({ children }: { children: ReactNode }) {
  return (
    <div data-testid="overview-summary" className="flex flex-wrap items-center gap-2">
      {children}
    </div>
  )
}

/** Stat is a small labelled number tile; `title` explains it on hover. */
export function Stat({ label, value, title, tone }: { label: string; value: ReactNode; title?: string; tone?: Tone }) {
  return (
    <div title={title} role="group" aria-label={label} className="grid min-w-16 gap-0.5 rounded border px-2 py-1">
      <span className={cn('text-base leading-tight font-semibold tabular-nums', tone && TEXT_CLASS[tone])}>{value}</span>
      <span className="text-[10px] tracking-wide text-muted-foreground uppercase">{label}</span>
    </div>
  )
}

/**
 * ReplicaBar shows ready replicas against desired as a bar; the updated
 * and available counts are in the tooltip.
 */
export function ReplicaBar({
  desired,
  ready,
  updated,
  available,
  label = 'ready',
}: {
  desired: number
  ready: number
  updated?: number
  available?: number
  label?: string
}) {
  const pct = desired > 0 ? Math.min(100, Math.round((ready / desired) * 100)) : ready > 0 ? 100 : 0
  const parts = [`${ready} of ${desired} ${label}`]
  if (updated !== undefined) parts.push(`${updated} up to date`)
  if (available !== undefined) parts.push(`${available} available`)
  return (
    <div className="grid gap-1" title={parts.join(' · ')}>
      <div className="flex items-baseline gap-1">
        <span className="text-base font-semibold tabular-nums">
          {ready}/{desired}
        </span>
        <span className="text-muted-foreground">{label}</span>
      </div>
      <div
        role="progressbar"
        aria-label={`Replicas ${label}`}
        aria-valuenow={ready}
        aria-valuemin={0}
        aria-valuemax={desired}
        className="h-1.5 w-40 overflow-hidden rounded-full bg-muted"
      >
        <div className={cn('h-full rounded-full', FILL_CLASS[replicaTone(desired, ready)])} style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}

/**
 * PodTemplate shows a workload's pod template: its containers (image,
 * ports, env, probes, resources) in the same layout as a running Pod,
 * without Logs/Shell (there is no pod to attach to).
 */
export function PodTemplate({ template }: { template: unknown }) {
  const spec = record(record(template).spec)
  const now = new Date(useNow())
  return (
    <div className="grid gap-2">
      {list(spec.initContainers).map((c) => (
        <ContainerSection key={`init-${str(c.name)}`} spec={c} status={undefined} init now={now} />
      ))}
      {list(spec.containers).map((c) => (
        <ContainerSection key={str(c.name)} spec={c} status={undefined} init={false} now={now} />
      ))}
    </div>
  )
}

const ROW_TONE: Record<string, Tone> = { ok: 'ok', warn: 'warn', error: 'error', pending: 'warn' }

/**
 * SelectedPods lists, live, the pods a selector matches in a namespace (a
 * workload's or a Service's pods); each name selects the Pod. It subscribes
 * only while the cluster is usable, like every table.
 */
export function SelectedPods({
  cluster,
  namespace,
  selector,
  onSelect,
}: {
  cluster: string
  namespace: string
  selector: string
  onSelect(ref: ObjectRef): void
}) {
  const q = useMemo<Query | null>(
    () =>
      selector
        ? { clusters: [cluster], gvr: PODS_GVR, namespaces: namespace ? [namespace] : [], labelSelector: selector, search: '' }
        : null,
    [cluster, namespace, selector],
  )
  const { state, loading, error } = useSubscription(q)
  if (!selector) return <p className="text-muted-foreground">No selector: matches no pods.</p>
  if (error) return <p className="text-status-warn">Pods unavailable: {error.message}</p>
  const rows = [...state.byKey.values()].sort((a, b) => a.name.localeCompare(b.name))
  if (rows.length === 0) return <p className="text-muted-foreground">{loading ? 'Loading pods…' : 'No matching pods.'}</p>
  return (
    <ul className="grid gap-0.5" aria-label="Pods">
      {rows.map((r) => (
        <li key={r.key} className="flex min-w-0 items-center gap-2">
          <span aria-hidden className={cn('size-2 shrink-0 rounded-full', FILL_CLASS[ROW_TONE[r.status] ?? 'idle'])} />
          <button
            type="button"
            className="truncate font-mono text-primary underline-offset-2 hover:underline"
            title={r.warning ? `${r.name}: ${r.warning}` : r.name}
            onClick={() => onSelect({ cluster: r.cluster, gvr: PODS_GVR, namespace: r.namespace, name: r.name })}
          >
            {r.name}
          </button>
          {r.warning && <span className="truncate text-status-warn">{r.warning}</span>}
        </li>
      ))}
    </ul>
  )
}

const isPlain = (v: unknown) => v === null || ['string', 'number', 'boolean'].includes(typeof v)

/**
 * Tree renders any JSON value readably: scalars inline, maps as key/value
 * rows, lists as items, deep or long parts collapsed. The generic overview
 * shows spec and status with it, so a kind without a dedicated overview
 * still reads without opening the YAML.
 */
export function Tree({ value, depth = 0 }: { value: unknown; depth?: number }) {
  if (isPlain(value)) return <span className="font-mono break-all">{value === null ? '—' : String(value)}</span>
  if (Array.isArray(value)) {
    if (value.length === 0) return <span className="text-muted-foreground">none</span>
    if (value.every(isPlain)) return <span className="font-mono break-all">{value.map(String).join(', ')}</span>
    const items = value.map((v, i) => (
      <div key={i} className="grid gap-1 border-l pl-2">
        <Tree value={v} depth={depth + 1} />
      </div>
    ))
    return depth > 1 && value.length > 3 ? (
      <Collapsible label={count(value.length, 'item')}>{items}</Collapsible>
    ) : (
      <div className="grid gap-1">{items}</div>
    )
  }
  const entries = Object.entries(record(value))
  if (entries.length === 0) return <span className="text-muted-foreground">empty</span>
  const rows = (
    <dl className="grid grid-cols-[minmax(6rem,max-content)_minmax(0,1fr)] gap-x-3 gap-y-1">
      {entries.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="min-w-0">
            <Tree value={v} depth={depth + 1} />
          </dd>
        </div>
      ))}
    </dl>
  )
  return depth > 2 && entries.length > 4 ? <Collapsible label={count(entries.length, 'field')}>{rows}</Collapsible> : rows
}
