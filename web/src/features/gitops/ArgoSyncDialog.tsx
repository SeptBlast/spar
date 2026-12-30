import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Input } from '@/components/ui/input'
import { ActionShell } from '@/features/actions/ActionShell'
import { errorText, objectLabel } from '@/features/actions/actionText'
import { TypedConfirm } from '@/features/actions/TypedConfirm'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { list, record, str } from '@/features/details/fields'
import { useObjectSubscription } from '@/features/details/useObjectSubscription'
import type { ObjectRef } from '@/transport/types'

/**
 * ArgoSyncDialog requests a sync of an Argo CD Application. A sync that prunes
 * deletes objects, so on a production cluster it needs the name typed (a dry
 * run deletes nothing).
 */
export function ArgoSyncDialog({ target, onClose }: { target: ObjectRef; onClose(): void }) {
  const transport = useTransport()
  const { readOnly, production } = useClusterGuards(target.cluster)
  const { object, error: loadError } = useObjectSubscription(target)
  const spec = record(object?.spec)
  const multiSource = list(spec.sources).length > 0
  const targetRevision = str(record(spec.source).targetRevision) || 'HEAD'
  const [revision, setRevision] = useState('')
  const [prune, setPrune] = useState(false)
  const [dryRun, setDryRun] = useState(false)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const needsName = production && prune && !dryRun

  const run = async () => {
    setBusy(true)
    setError(null)
    try {
      await transport.call('ArgoSync', target, {
        revision: revision.trim(),
        prune,
        dryRun,
        confirm: needsName ? typed : '',
      })
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
    }
  }

  const check = (label: string, checked: boolean, onChange: (v: boolean) => void) => (
    <label className="flex items-center gap-2 text-sm">
      <input
        type="checkbox"
        className="size-3.5 accent-primary"
        checked={checked}
        onChange={(e) => onChange(e.target.checked)}
      />
      {label}
    </label>
  )

  return (
    <ActionShell
      title={`Sync ${target.name}`}
      description={objectLabel(target)}
      error={error ?? loadError?.message ?? null}
      busy={busy}
      readOnly={readOnly}
      confirmLabel="Sync"
      confirmDisabled={needsName && typed !== target.name}
      destructive={prune && !dryRun}
      onConfirm={() => void run()}
      onClose={onClose}
    >
      {!multiSource && (
        <label className="grid gap-1.5 text-sm">
          <span>Revision</span>
          <Input
            value={revision}
            placeholder={`Target revision (${targetRevision})`}
            autoComplete="off"
            spellCheck={false}
            onChange={(e) => setRevision(e.target.value)}
          />
        </label>
      )}
      {check('Prune (delete resources no longer in Git)', prune, setPrune)}
      {check('Dry run (change nothing)', dryRun, setDryRun)}
      {needsName && <TypedConfirm phrase={target.name} value={typed} onChange={setTyped} />}
    </ActionShell>
  )
}
