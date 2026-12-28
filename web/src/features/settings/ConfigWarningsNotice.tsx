import { X } from 'lucide-react'
import { Notice } from '@/components/Notice'
import { Button } from '@/components/ui/button'
import { useAppSettings } from './appSettings'

/** Points at Settings when config.yaml has warnings; once per launch. */
export function ConfigWarningsNotice() {
  const count = useAppSettings((s) => s.configWarnings?.length ?? 0)
  const dismissed = useAppSettings((s) => s.configWarningsDismissed)
  if (!count || dismissed) return null
  return (
    <Notice role="status" className="shrink-0 border-b">
      <p className="min-w-0 flex-1">
        config.yaml has {count} {count === 1 ? 'warning' : 'warnings'}, see Settings
      </p>
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => useAppSettings.getState().dismissConfigWarnings()}>
        <X />
      </Button>
    </Notice>
  )
}
