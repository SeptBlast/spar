import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { formatAge, useNow } from '@/lib/age'
import type { ObjectRef, RolloutRevision } from '@/transport/types'
import { ActionShell } from './ActionShell'
import { errorText, objectLabel } from './actionText'
import { useClusterGuards } from './useClusterGuards'

/**
 * UndoDialog rolls a workload back to a revision picked from its history,
 * the newest one before the current by default.
 */
export function UndoDialog({ target, onClose }: { target: ObjectRef; onClose(): void }) {
  const transport = useTransport()
  const { readOnly } = useClusterGuards(target.cluster)
  const [history, setHistory] = useState<RolloutRevision[] | null>(null)
  const [picked, setPicked] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const now = useNow()

  // The target is fixed for the dialog's lifetime (it is keyed per request).
  useEffect(() => {
    let cancelled = false
    transport.call('RolloutHistory', target).then(
      (list) => {
        if (cancelled) return
        const sorted = [...(list ?? [])].sort((a, b) => b.revision - a.revision)
        setHistory(sorted)
        setPicked(sorted.find((r) => !r.current)?.revision ?? null)
      },
      (e: unknown) => {
        if (!cancelled) setError(errorText(e))
      },
    )
    return () => {
      cancelled = true
    }
  }, [transport, target])

  const run = async () => {
    if (picked === null) return
    setBusy(true)
    setError(null)
    try {
      await transport.call('Rollout', target, 'undo', picked)
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
    }
  }

  return (
    <ActionShell
      title={`Undo rollout of ${target.name}`}
      description={objectLabel(target)}
      error={error}
      busy={busy}
      readOnly={readOnly}
      confirmLabel="Roll back"
      confirmDisabled={picked === null}
      onConfirm={() => void run()}
      onClose={onClose}
    >
      {history === null ? (
        !error && <p className="text-sm text-muted-foreground">Loading history…</p>
      ) : history.every((r) => r.current) ? (
        <p className="text-sm text-muted-foreground">There is no earlier revision to roll back to.</p>
      ) : null}
      {history && history.length > 0 && (
        <fieldset className="grid max-h-72 gap-1 overflow-y-auto">
          <legend className="sr-only">Revision</legend>
          {history.map((r) => (
            <label key={r.revision} className="flex items-start gap-2 rounded-md border p-2 text-xs">
              <input
                type="radio"
                name="revision"
                className="mt-0.5 accent-primary"
                checked={picked === r.revision}
                disabled={r.current}
                onChange={() => setPicked(r.revision)}
              />
              <span className="grid min-w-0 flex-1 gap-0.5">
                <span className="font-medium">
                  Revision {r.revision}
                  {r.current && ' (current)'}
                  <span className="ml-2 font-normal text-muted-foreground">{formatAge(new Date(r.createdAt), new Date(now))}</span>
                </span>
                {r.changeCause && <span className="break-words">{r.changeCause}</span>}
                <span className="font-mono break-all text-muted-foreground">{(r.image ?? []).join(', ')}</span>
              </span>
            </label>
          ))}
        </fieldset>
      )}
    </ActionShell>
  )
}
