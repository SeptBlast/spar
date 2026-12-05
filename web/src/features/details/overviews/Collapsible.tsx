import { ChevronRight } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import { cn } from '@/lib/utils'

/**
 * Collapsible is a disclosure: a button showing `label` (with the count,
 * e.g. "25 Environment Variables") that shows or hides its content. Long
 * sections start collapsed (spec §6.6); the content is not rendered while
 * collapsed.
 */
export function Collapsible({
  label,
  defaultOpen = false,
  children,
}: {
  label: string
  defaultOpen?: boolean
  children: ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen)
  const id = useId()
  return (
    <div className="grid gap-1">
      <button
        type="button"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        className="flex w-fit items-center gap-1 rounded text-left text-primary underline-offset-2 hover:underline"
        onClick={() => setOpen((o) => !o)}
      >
        <ChevronRight aria-hidden className={cn('size-3 shrink-0 transition-transform', open && 'rotate-90')} />
        {label}
      </button>
      {open && (
        <div id={id} className="grid gap-1 pl-4">
          {children}
        </div>
      )}
    </div>
  )
}

