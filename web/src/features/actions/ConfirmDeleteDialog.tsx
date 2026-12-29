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
import { isCancelled, SparError, toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { GuardedButton } from './GuardedButton'
import { TypedConfirm } from './TypedConfirm'
import type { ClusterGuards } from './useClusterGuards'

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

const keyOf = (r: ObjectRef) => [r.cluster, r.gvr.group, r.gvr.resource, r.namespace, r.name].join('\n')

interface Outcome {
  ref: ObjectRef
  /** Absent: deleted. */
  error?: unknown
}

/**
 * ConfirmDeleteDialog guards Delete and DeleteMany (spec §6.4). One object
 * is a Delete; on a Production cluster it needs the object's name typed.
 * Several objects are one DeleteMany per cluster; each production cluster
 * needs "delete <count>" (counting its objects) typed, which is passed as
 * `confirm` and checked by the backend. Objects on read-only clusters are
 * left out with a notice; only read-only targets disable Delete. After a
 * partial failure the button retries only the objects that failed, with the
 * count of those. A cancellation is silent. Mount it per use (it keeps the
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
  const many = targets.length > 1
  const confirmations = [...new Set(pending.filter((r) => guardsOf(r).production).map((r) => r.cluster))].map(
    (cluster) => ({
      cluster,
      phrase: many ? `delete ${pending.filter((r) => r.cluster === cluster).length}` : pending[0].name,
    }),
  )
  const confirmed = confirmations.every((c) => typed[c.cluster] === c.phrase)

  const bulk = shown.length > 1
  const retrying = remaining.length < targets.length
  const label = retrying ? `Retry ${pending.length} failed` : bulk ? `Delete ${shown.length} objects` : 'Delete'
  const describe = (r: ObjectRef) =>
    `${multiCluster ? `${nameOf(r.cluster)}: ` : ''}${r.namespace ? `${r.namespace}/` : ''}${r.name}`

  /** Delete one cluster's objects, reporting each. */
  const deleteOn = async (cluster: string, refs: ObjectRef[]): Promise<Outcome[]> => {
    const confirm = guardsOf(refs[0]).production ? (typed[cluster] ?? '') : ''
    try {
      if (!many) {
        await transport.call('Delete', refs[0], { confirm })
        return [{ ref: refs[0] }]
      }
      const results = (await transport.call('DeleteMany', refs, { confirm })) ?? []
      const byKey = new Map(results.map((x) => [keyOf(x.ref), x]))
      return refs.map((ref) => {
        const result = byKey.get(keyOf(ref))
        if (!result) return { ref, error: 'no result from the backend' }
        return result.error ? { ref, error: new SparError(result.error.code, result.error.message) } : { ref }
      })
    } catch (error) {
      return refs.map((ref) => ({ ref, error }))
    }
  }

  const run = async () => {
    setBusy(true)
    setFailures([])
    const clusters = [...new Set(pending.map((r) => r.cluster))]
    const outcomes = (
      await Promise.all(clusters.map((c) => deleteOn(c, pending.filter((r) => r.cluster === c))))
    ).flat()
    setBusy(false)
    const deleted = outcomes.filter((o) => !o.error).map((o) => o.ref)
    const failed = outcomes.filter((o) => o.error)
    if (deleted.length > 0) onDeleted?.(deleted)
    setRemaining(failed.map((o) => o.ref))
    setFailures(
      failed
        .filter((o) => !isCancelled(o.error))
        .map((o) => {
          const where = multiCluster ? `${nameOf(o.ref.cluster)}: ` : ''
          return `${where}${o.ref.name}: ${toSparError(o.error).message}`
        }),
    )
    if (failed.length === 0) onOpenChange(false)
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
          <TypedConfirm
            key={cluster}
            phrase={phrase}
            cluster={multiCluster ? nameOf(cluster) : undefined}
            value={typed[cluster] ?? ''}
            onChange={(v) => setTyped((t) => ({ ...t, [cluster]: v }))}
          />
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
