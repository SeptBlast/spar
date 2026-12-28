import { X } from 'lucide-react'
import { useTransport } from '@/app/spar'
import { Notice } from '@/components/Notice'
import { Button } from '@/components/ui/button'
import { isReleaseURL, useUpdates } from './updateStore'

/** Announces a newer release until dismissed for that version. */
export function UpdateNotice() {
  const t = useTransport()
  const info = useUpdates((s) => s.info)
  const dismissedVersion = useUpdates((s) => s.dismissedVersion)
  if (!info?.newer || info.latest === dismissedVersion) return null
  return (
    <Notice role="status" className="shrink-0 border-b">
      <div className="min-w-0 flex-1">
        <p className="font-medium">Spar {info.latest} is available</p>
        <p className="text-muted-foreground">Update with: brew upgrade --cask spar</p>
      </div>
      {isReleaseURL(info.url) && (
        <Button size="xs" variant="outline" onClick={() => t.openURL(info.url)}>
          View release
        </Button>
      )}
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => useUpdates.getState().dismiss(info.latest)}>
        <X />
      </Button>
    </Notice>
  )
}
