import { Info, TriangleAlert } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '@/lib/utils'

/**
 * The strip used for app-wide notices. An `alert` is a warning announced at
 * once; a `status` is an informational, polite one.
 */
export function Notice({ role, className, children }: { role: 'alert' | 'status'; className?: string; children: ReactNode }) {
  const Icon = role === 'alert' ? TriangleAlert : Info
  return (
    <div role={role} className={cn('flex items-start gap-2 p-2 text-xs', role === 'alert' ? 'bg-status-warn/10' : 'bg-muted', className)}>
      <Icon aria-hidden className={cn('size-4 shrink-0', role === 'alert' && 'text-status-warn')} />
      {children}
    </div>
  )
}
