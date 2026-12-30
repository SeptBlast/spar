import { useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { shortName } from '@/features/clusters/health'
import type { Transport } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { ActionShell } from './ActionShell'
import { errorText, objectLabel } from './actionText'
import { WORKLOAD_ACTIONS, type WorkloadAction } from './workloadActions'

/** The actions that need no input. */
export type SimpleAction = Exclude<WorkloadAction, 'scale' | 'undo' | 'drain' | 'forward' | 'argo-sync'>

const CALLS: Record<SimpleAction, (t: Transport, ref: ObjectRef) => Promise<unknown>> = {
  restart: (t, r) => t.call('Rollout', r, 'restart', 0),
  pause: (t, r) => t.call('Rollout', r, 'pause', 0),
  resume: (t, r) => t.call('Rollout', r, 'resume', 0),
  trigger: (t, r) => t.call('TriggerCronJob', r),
  suspend: (t, r) => t.call('SuspendCronJob', r, true),
  unsuspend: (t, r) => t.call('SuspendCronJob', r, false),
  cordon: (t, r) => t.call('Cordon', r, true),
  uncordon: (t, r) => t.call('Cordon', r, false),
  'argo-refresh': (t, r) => t.call('ArgoRefresh', r, false),
  'argo-hard-refresh': (t, r) => t.call('ArgoRefresh', r, true),
  'flux-reconcile': (t, r) => t.call('FluxReconcile', r, false),
  'flux-reset': (t, r) => t.call('FluxReconcile', r, true),
  'flux-suspend': (t, r) => t.call('FluxSuspend', r, true),
  'flux-resume': (t, r) => t.call('FluxSuspend', r, false),
}

/** What a skipped object was not. */
const DONE: Record<SimpleAction, string> = {
  restart: 'restarted',
  pause: 'paused',
  resume: 'resumed',
  trigger: 'triggered',
  suspend: 'suspended',
  unsuspend: 'resumed',
  cordon: 'cordoned',
  uncordon: 'uncordoned',
  'argo-refresh': 'refreshed',
  'argo-hard-refresh': 'refreshed',
  'flux-reconcile': 'reconciled',
  'flux-reset': 'reconciled',
  'flux-suspend': 'suspended',
  'flux-resume': 'resumed',
}

/**
 * ActionDialog confirms an action that takes no input, on one object or a
 * bulk selection. Objects on read-only clusters are left out; a retry after
 * a partial failure repeats only what failed. Triggering a CronJob reports
 * the Job it created.
 */
export function ActionDialog({
  action,
  targets,
  onClose,
}: {
  action: SimpleAction
  targets: ObjectRef[]
  onClose(): void
}) {
  const transport = useTransport()
  const clusters = useStore(useClusterStore(), (s) => s.clusters)
  const readOnlyIds = new Set(clusters.filter((c) => c.tags.readOnly).map((c) => c.id))
  const writable = targets.filter((r) => !readOnlyIds.has(r.cluster))
  const skipped = targets.filter((r) => readOnlyIds.has(r.cluster))
  const [remaining, setRemaining] = useState(targets)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [job, setJob] = useState<string | null>(null)
  const pending = remaining.filter((r) => !readOnlyIds.has(r.cluster))
  const bulk = targets.length > 1
  const label = WORKLOAD_ACTIONS[action].label
  const blocked = writable.length === 0
  const shown = blocked ? targets : writable
  const what = bulk ? `${shown.length} ${shown.length === 1 ? 'object' : 'objects'}` : targets[0].name
  // A bulk selection can span clusters with same-named objects.
  const describe = (r: ObjectRef) => {
    if (!bulk) return objectLabel(r)
    const cluster = clusters.find((c) => c.id === r.cluster)?.name ?? r.cluster
    return `${shortName(cluster)}: ${objectLabel(r)}`
  }

  const run = async () => {
    setBusy(true)
    setError(null)
    const failed: ObjectRef[] = []
    const messages: string[] = []
    for (const r of pending) {
      try {
        const result = await CALLS[action](transport, r)
        if (action === 'trigger') setJob(String(result))
      } catch (e) {
        failed.push(r)
        const text = errorText(e)
        if (text !== null) messages.push(bulk ? `${describe(r)}: ${text}` : text)
      }
    }
    setBusy(false)
    setRemaining(failed)
    setError(messages.length > 0 ? messages.join('\n') : null)
    if (failed.length === 0 && action !== 'trigger') onClose()
  }

  if (job !== null) {
    return (
      <Dialog open onOpenChange={(o) => !o && onClose()}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>Job created</DialogTitle>
            <DialogDescription role="status">
              Created Job {job} from CronJob {targets[0].name}.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button onClick={onClose}>Close</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    )
  }

  const confirmLabel = label.replace('…', '')
  return (
    <ActionShell
      title={`${confirmLabel}: ${what}?`}
      description={shown.map(describe).join(', ')}
      error={error}
      busy={busy}
      readOnly={blocked}
      confirmLabel={remaining.length < targets.length ? `Retry ${pending.length} failed` : confirmLabel}
      confirmDisabled={pending.length === 0}
      onConfirm={() => void run()}
      onClose={onClose}
    >
      {!blocked && skipped.length > 0 && (
        <p role="note" className="text-sm text-status-warn">
          Read-only, not {DONE[action]}: {skipped.map(describe).join(', ')}
        </p>
      )}
    </ActionShell>
  )
}
