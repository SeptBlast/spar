import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { CHIP_MAX, truncate } from './podFormat'

/**
 * PropertiesTable is the two-column name/value grid of a detail section
 * (spec §6.6). Rows with no value are left out by `Prop`.
 */
export function PropertiesTable({ children, className }: { children: ReactNode; className?: string }) {
  return <dl className={cn('grid grid-cols-[minmax(7rem,max-content)_minmax(0,1fr)] gap-x-4 gap-y-1.5', className)}>{children}</dl>
}

/** Prop is one row; it renders nothing when `children` is empty. */
export function Prop({ label, children, testId }: { label: string; children: ReactNode; testId?: string }) {
  if (children === null || children === undefined || children === false || children === '') return null
  if (Array.isArray(children) && children.length === 0) return null
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words" data-testid={testId}>
        {children}
      </dd>
    </>
  )
}


/** Chip is one rounded monospace value. */
export function Chip({
  children,
  title,
  className,
  ...data
}: {
  children: string
  title?: string
  className?: string
} & Record<`data-${string}`, string | undefined>) {
  return (
    <li
      title={title ?? (children.length > CHIP_MAX ? children : undefined)}
      className={cn('max-w-full truncate rounded border bg-muted/50 px-1.5 py-0.5 font-mono text-[11px]', className)}
      {...data}
    >
      {truncate(children)}
    </li>
  )
}

/** KeyValueChips renders `key=value` chips, full text in the title. */
export function KeyValueChips({ entries }: { entries: [string, string][] }) {
  return (
    <ul className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => (
        <Chip key={k} title={`${k}=${v}`}>{`${k}=${v}`}</Chip>
      ))}
    </ul>
  )
}
