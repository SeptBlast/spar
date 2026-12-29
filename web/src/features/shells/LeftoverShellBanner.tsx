import { X } from 'lucide-react'
import { Notice } from '@/components/Notice'
import { Button } from '@/components/ui/button'
import { useLeftoverShells } from './leftovers'

/** An app-wide warning for each privileged pod left on a cluster. */
export function LeftoverShellBanner() {
  const messages = useLeftoverShells((s) => s.messages)
  return messages.map((message) => (
    <Notice key={message} role="alert" className="shrink-0 border-b">
      <p className="min-w-0 flex-1 break-words">{message}</p>
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => useLeftoverShells.getState().dismiss(message)}>
        <X />
      </Button>
    </Notice>
  ))
}
