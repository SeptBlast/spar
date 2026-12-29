import type { ReactNode } from 'react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { GuardedButton } from './GuardedButton'

/**
 * ActionShell is the frame every action dialog shares: title, body, inline
 * error, Cancel and the guarded confirm button. It does not close while the
 * call runs.
 */
export function ActionShell({
  title,
  description,
  error,
  busy,
  readOnly,
  confirmLabel,
  confirmDisabled = false,
  destructive = false,
  onConfirm,
  onClose,
  children,
}: {
  title: string
  description: string
  error: string | null
  busy: boolean
  readOnly: boolean
  confirmLabel: string
  confirmDisabled?: boolean
  destructive?: boolean
  onConfirm(): void
  onClose(): void
  children?: ReactNode
}) {
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{title}</DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        {children}
        {error && (
          <p role="alert" className="text-sm break-words whitespace-pre-line text-status-error">
            {error}
          </p>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onClose}>
            Cancel
          </Button>
          <GuardedButton
            variant={destructive ? 'destructive' : 'default'}
            readOnly={readOnly}
            disabled={busy || confirmDisabled}
            onClick={onConfirm}
          >
            {confirmLabel}
          </GuardedButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
