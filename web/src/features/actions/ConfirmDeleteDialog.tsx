import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { GuardedButton } from './GuardedButton'

interface ConfirmDeleteDialogProps {
  open: boolean
  /** One object (detail panel) or several (table multi-select). */
  targets: ObjectRef[]
  production: boolean
  readOnly: boolean
  onOpenChange(open: boolean): void
  /** The targets that were deleted, also on partial failure. */
  onDeleted?(deleted: ObjectRef[]): void
}

/**
 * The phrase a production delete needs: the object's name for one object,
 * "delete <count>" for a bulk delete.
 */
function confirmPhrase(targets: ObjectRef[]): string {
  return targets.length === 1 ? targets[0].name : `delete ${targets.length}`
}

/**
 * ConfirmDeleteDialog guards Delete (spec §6.4). On a Production cluster the
 * Delete button stays disabled until the typed text equals the object's name
 * (or "delete <count>" for several objects); elsewhere it is a plain
 * confirmation. A read-only cluster can never delete. Each object's Delete
 * call passes `{ confirm }`: the typed name for one object, each object's
 * own name for a confirmed production bulk delete (the backend checks the
 * name per object). After a partial failure the button retries only the
 * objects that failed. Mount it per use (it keeps the typed text and the
 * remaining targets while mounted).
 */
export function ConfirmDeleteDialog({ open, targets, production, readOnly, onOpenChange, onDeleted }: ConfirmDeleteDialogProps) {
  const transport = useTransport()
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [failures, setFailures] = useState<string[]>([])
  // What is still to delete: all targets at first, then only the ones
  // that failed, so a retry never resends an object already deleted.
  const [remaining, setRemaining] = useState<ObjectRef[]>(targets)

  const bulk = targets.length > 1
  const phrase = confirmPhrase(targets)
  const confirmed = !production || typed === phrase
  const retrying = remaining.length < targets.length
  const label = retrying ? `Retry ${remaining.length} failed` : bulk ? `Delete ${targets.length} objects` : 'Delete'

  const run = async () => {
    const batch = remaining
    setBusy(true)
    setFailures([])
    const results = await Promise.allSettled(
      batch.map((r) => {
        const confirm = !production ? '' : bulk ? r.name : typed
        return transport.call('Delete', r, { confirm })
      }),
    )
    setBusy(false)
    const deleted: ObjectRef[] = []
    const failedRefs: ObjectRef[] = []
    const failed: string[] = []
    results.forEach((res, i) => {
      if (res.status === 'fulfilled') deleted.push(batch[i])
      else {
        failedRefs.push(batch[i])
        failed.push(`${batch[i].name}: ${toSparError(res.reason).message}`)
      }
    })
    if (deleted.length > 0) onDeleted?.(deleted)
    setRemaining(failedRefs)
    if (failed.length > 0) setFailures(failed)
    else onOpenChange(false)
  }

  return (
    <Dialog open={open} onOpenChange={(o) => !busy && onOpenChange(o)}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{bulk ? `Delete ${targets.length} objects?` : `Delete ${targets[0]?.name ?? ''}?`}</DialogTitle>
          <DialogDescription>
            {bulk
              ? targets.map((t) => (t.namespace ? `${t.namespace}/${t.name}` : t.name)).join(', ')
              : targets[0]?.namespace
                ? `In namespace ${targets[0].namespace}.`
                : 'Cluster-scoped object.'}{' '}
            This cannot be undone.
          </DialogDescription>
        </DialogHeader>
        {production && !readOnly && (
          <label className="grid gap-1.5 text-sm">
            <span>
              This is a production cluster. Type <code className="rounded bg-muted px-1 font-mono">{phrase}</code> to
              confirm.
            </span>
            <Input
              aria-label={`Type ${phrase} to confirm`}
              autoComplete="off"
              spellCheck={false}
              value={typed}
              onChange={(e) => setTyped(e.target.value)}
            />
          </label>
        )}
        {failures.length > 0 && (
          <ul role="alert" className="grid gap-1 text-sm text-status-error">
            {failures.map((f) => (
              <li key={f}>{f}</li>
            ))}
          </ul>
        )}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <GuardedButton
            variant="destructive"
            readOnly={readOnly}
            disabled={!confirmed || busy || remaining.length === 0}
            onClick={() => void run()}
          >
            {label}
          </GuardedButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
