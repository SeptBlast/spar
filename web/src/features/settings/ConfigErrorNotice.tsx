import { TriangleAlert, X } from 'lucide-react'
import type { ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import { useAppSettings } from './appSettings'

/** The warning that config.yaml was replaced by defaults, with the backend's detail. */
export function ConfigErrorNotice({ message, className, children }: { message: string; className?: string; children?: ReactNode }) {
  return (
    <div role="alert" className={cn('flex items-start gap-2 bg-status-warn/10 p-2 text-xs', className)}>
      <TriangleAlert aria-hidden className="size-4 shrink-0 text-status-warn" />
      <div className="min-w-0 flex-1">
        <p className="font-medium">
          Spar could not read config.yaml; defaults are in use and cluster read-only/production tags are not applied.
          The original was saved as config.yaml.invalid-…
        </p>
        <p className="break-all text-muted-foreground">{message}</p>
      </div>
      {children}
    </div>
  )
}

/** The app-wide notice: stays until dismissed, and comes back on restart. */
export function ConfigErrorBanner() {
  const message = useAppSettings((s) => s.configError)
  const dismissed = useAppSettings((s) => s.configErrorDismissed)
  if (!message || dismissed) return null
  return (
    <ConfigErrorNotice message={message} className="shrink-0 border-b">
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => useAppSettings.getState().dismissConfigError()}>
        <X />
      </Button>
    </ConfigErrorNotice>
  )
}
