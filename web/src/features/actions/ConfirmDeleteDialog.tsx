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
import type { ClusterGuards } from './useClusterGuards'

/** How many Delete calls run at once, so a large batch is not rate limited. */
export const DELETE_CONCURRENCY = 4

interface ConfirmDeleteDialogProps {
  open: boolean
  /** One object (detail panel) or several (table multi-select). */
  targets: ObjectRef[]
  production: boolean
  readOnly: boolean
  /**
   * Guards per cluster ID when the targets span clusters (merged compare),
   * overriding `production` and `readOnly` for those clusters.
   */
  clusterGuards?: Record<string, ClusterGuards & { name: string }>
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

/** forEachLimited runs `fn` over `items`, `limit` at a time, settling each. */
async function forEachLimited<T>(
  items: T[],
  limit: number,
  fn: (item: T) => Promise<unknown>,
): Promise<PromiseSettledResult<unknown>[]> {
  const results: PromiseSettledResult<unknown>[] = new Array(items.length)
  let next = 0
  const worker = async () => {
    while (next < items.length) {
      const i = next++
      ;[results[i]] = await Promise.allSettled([fn(items[i])])
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker))
  return results
}

/**
 * ConfirmDeleteDialog guards Delete (spec §6.4). On a Production cluster the
 * Delete button stays disabled until the typed text equals the object's name
 * (or "delete <count>" for several objects); elsewhere it is a plain
 * confirmation. Guards apply per cluster: each production cluster has its
 * own phrase (counting its objects), and objects on read-only clusters are
 * left out with a notice; only read-only targets disable Delete. Each
 * Delete call passes `{ confirm }`: the object's name on a confirmed
 * production cluster (the backend checks it per object), else ''. At most
 * DELETE_CONCURRENCY run at once. After a partial failure the button
 * retries only the objects that failed. Mount it per use (it keeps the
 * typed text and the remaining targets while mounted).
 */
export function ConfirmDeleteDialog({
  open,
  targets,
  production,
  readOnly,
  clusterGuards,
  onOpenChange,
  onDeleted,
}: ConfirmDeleteDialogProps) {
  const transport = useTransport()
  const [typed, setTyped] = useState<Record<string, string>>({})
  const [busy, setBusy] = useState(false)
  const [failures, setFailures] = useState<string[]>([])
  // What is still to delete: all targets at first, then only the ones
  // that failed, so a retry never resends an object already deleted.
  const [remaining, setRemaining] = useState<ObjectRef[]>(targets)

  const guardsOf = (r: ObjectRef) => clusterGuards?.[r.cluster] ?? { production, readOnly }
  const nameOf = (cluster: string) => clusterGuards?.[cluster]?.name ?? cluster
  const writable = targets.filter((r) => !guardsOf(r).readOnly)
  const blocked = writable.length === 0
  const shown = blocked ? targets : writable
  const excluded = targets.filter((r) => guardsOf(r).readOnly)
  const pending = remaining.filter((r) => !guardsOf(r).readOnly)
  const multiCluster = new Set(targets.map((r) => r.cluster)).size > 1
  const confirmations = [...new Set(writable.filter((r) => guardsOf(r).production).map((r) => r.cluster))].map(
    (cluster) => ({ cluster, phrase: confirmPhrase(writable.filter((r) => r.cluster === cluster)) }),
  )
  const confirmed = confirmations.every((c) => typed[c.cluster] === c.phrase)

  const bulk = shown.length > 1
  const retrying = remaining.length < targets.length
  const label = retrying ? `Retry ${pending.length} failed` : bulk ? `Delete ${shown.length} objects` : 'Delete'
  const describe = (r: ObjectRef) =>
    `${multiCluster ? `${nameOf(r.cluster)}: ` : ''}${r.namespace ? `${r.namespace}/` : ''}${r.name}`

  const run = async () => {
    const batch = pending
    setBusy(true)
    setFailures([])
    const results = await forEachLimited(batch, DELETE_CONCURRENCY, (r) =>
      transport.call('Delete', r, { confirm: guardsOf(r).production ? r.name : '' }),
    )
    setBusy(false)
    const deleted: ObjectRef[] = []
    const failedRefs: ObjectRef[] = []
    const failed: string[] = []
    results.forEach((res, i) => {
      if (res.status === 'fulfilled') deleted.push(batch[i])
      else {
        failedRefs.push(batch[i])
        const where = multiCluster ? `${nameOf(batch[i].cluster)}: ` : ''
        failed.push(`${where}${batch[i].name}: ${toSparError(res.reason).message}`)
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
          <DialogTitle>{bulk ? `Delete ${shown.length} objects?` : `Delete ${shown[0]?.name ?? ''}?`}</DialogTitle>
          <DialogDescription>
            {bulk
              ? shown.map(describe).join(', ')
              : shown[0]?.namespace
                ? `In namespace ${shown[0].namespace}.`
                : 'Cluster-scoped object.'}{' '}
            This cannot be undone.
          </DialogDescription>
        </DialogHeader>
        {!blocked && excluded.length > 0 && (
          <p role="note" className="text-sm text-status-warn">
            Read-only, not deleted: {excluded.map(describe).join(', ')}
          </p>
        )}
        {confirmations.map(({ cluster, phrase }) => (
          <label key={cluster} className="grid gap-1.5 text-sm">
            <span>
              {multiCluster ? `${nameOf(cluster)} is` : 'This is'} a production cluster. Type{' '}
              <code className="rounded bg-muted px-1 font-mono">{phrase}</code> to confirm.
            </span>
            <Input
              aria-label={`Type ${phrase} to confirm${multiCluster ? ` on ${nameOf(cluster)}` : ''}`}
              autoComplete="off"
              spellCheck={false}
              value={typed[cluster] ?? ''}
              onChange={(e) => setTyped((t) => ({ ...t, [cluster]: e.target.value }))}
            />
          </label>
        ))}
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
            readOnly={blocked}
            disabled={!confirmed || busy || pending.length === 0}
            onClick={() => void run()}
          >
            {label}
          </GuardedButton>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
