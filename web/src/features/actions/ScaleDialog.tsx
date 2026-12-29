import { useState } from 'react'
import { useTransport } from '@/app/spar'
import { Input } from '@/components/ui/input'
import { record } from '@/features/details/fields'
import { useObjectSubscription } from '@/features/details/useObjectSubscription'
import type { ObjectRef } from '@/transport/types'
import { ActionShell } from './ActionShell'
import { errorText, objectLabel } from './actionText'
import { TypedConfirm } from './TypedConfirm'
import { useClusterGuards } from './useClusterGuards'

/**
 * ScaleDialog sets a workload's replicas, starting from the current count.
 * Scaling to 0 on a production cluster needs the object's name typed.
 */
export function ScaleDialog({ target, onClose }: { target: ObjectRef; onClose(): void }) {
  const transport = useTransport()
  const { readOnly, production } = useClusterGuards(target.cluster)
  const { object, error: loadError } = useObjectSubscription(target)
  const current = record(object?.spec).replicas
  const [edited, setEdited] = useState<string | null>(null)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const value = edited ?? (typeof current === 'number' ? String(current) : '')
  const replicas = /^\d+$/.test(value) ? Number(value) : null
  // The API's replica count is an int32.
  const valid = replicas !== null && replicas <= 2 ** 31 - 1
  const needsName = production && replicas === 0

  const run = async () => {
    if (replicas === null) return
    setBusy(true)
    setError(null)
    try {
      await transport.call('Scale', target, replicas, { confirm: needsName ? typed : '' })
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
    }
  }

  return (
    <ActionShell
      title={`Scale ${target.name}`}
      description={objectLabel(target)}
      error={error ?? loadError?.message ?? null}
      busy={busy}
      readOnly={readOnly}
      confirmLabel="Scale"
      confirmDisabled={!valid || (needsName && typed !== target.name)}
      destructive={needsName}
      onConfirm={() => void run()}
      onClose={onClose}
    >
      <label className="grid gap-1.5 text-sm">
        <span>
          Replicas
          {typeof current === 'number' && <span className="text-muted-foreground"> (currently {current})</span>}
        </span>
        <Input type="number" min={0} step={1} value={value} onChange={(e) => setEdited(e.target.value)} />
      </label>
      {needsName && <TypedConfirm phrase={target.name} value={typed} onChange={setTyped} />}
    </ActionShell>
  )
}
