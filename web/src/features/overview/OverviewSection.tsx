import { ChevronRight } from 'lucide-react'
import { useId, type ReactNode } from 'react'
import { cn } from '@/lib/utils'
import { useCollapsedSections } from './collapsedSections'

/**
 * OverviewSection is a titled section of the Overview whose heading shows or
 * hides it. A closed section's content is not rendered.
 */
export function OverviewSection({ title, children }: { title: string; children: ReactNode }) {
  const open = useCollapsedSections((s) => !s.closed[title])
  const toggle = useCollapsedSections((s) => s.toggle)
  const id = useId()
  return (
    <section aria-label={title} className="grid gap-2">
      <h3>
        <button
          type="button"
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          onClick={() => toggle(title)}
          className="flex items-center gap-1 rounded text-xs font-semibold tracking-wide text-muted-foreground uppercase hover:text-foreground"
        >
          <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', open && 'rotate-90')} />
          {title}
        </button>
      </h3>
      {open && (
        <div id={id} className="grid gap-2">
          {children}
        </div>
      )}
    </section>
  )
}
