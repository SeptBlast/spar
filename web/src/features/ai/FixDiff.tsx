import { lazy, Suspense, useEffect, useMemo, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { normalizeForDiff } from '@/features/compare/normalize'
import { isCancelled, toSparError } from '@/transport/transport'
import type { KubeObject, ObjectRef } from '@/transport/types'
import { changedLines, keepServerFields, kubectlApply } from './fixText'

// It brings Monaco: load it only on a conflict.
const ConflictDialog = lazy(() => import('@/features/editor/ConflictDialog').then((m) => ({ default: m.ConflictDialog })))

/**
 * FixDiff is a suggested fix for one object: the lines it changes against the
 * live object, and Apply, which is the editor's save (spec §7.2). The patch is
 * applied at resourceVersion, that of the object the model was shown, so a
 * change made since is a conflict.
 */
export function FixDiff({
  objRef,
  patch,
  resourceVersion,
  onDiscard,
}: {
  objRef: ObjectRef
  patch: string
  resourceVersion: string
  /** The user discarded the fix in the conflict view: stop offering it. */
  onDiscard?(): void
}) {
  const t = useTransport()
  const { readOnly } = useClusterGuards(objRef.cluster)
  const [live, setLive] = useState<KubeObject | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [applied, setApplied] = useState(false)
  const [conflict, setConflict] = useState(false)
  const [copied, setCopied] = useState(false)

  useEffect(() => {
    let current = true
    t.call('Get', objRef, { revealSecret: false }).then(
      (o) => current && setLive(o),
      (e: unknown) => current && setError(toSparError(e).message),
    )
    return () => {
      current = false
    }
  }, [t, objRef])

  const changes = useMemo(() => (live ? changedLines(normalizeForDiff(live.yaml), normalizeForDiff(patch)) : null), [live, patch])

  const apply = async () => {
    setBusy(true)
    setError(null)
    try {
      if (await t.call('Apply', objRef, patch, resourceVersion)) setApplied(true)
    } catch (e) {
      const err = toSparError(e)
      if (err.code === 'conflict') setConflict(true)
      else if (!isCancelled(err)) setError(err.message)
    } finally {
      setBusy(false)
    }
  }

  const command = kubectlApply(patch)
  const copy = () => {
    navigator.clipboard.writeText(command).then(
      () => setCopied(true),
      () => setError('Could not copy to the clipboard.'),
    )
  }

  return (
    <div className="space-y-2">
      <h3 className="font-semibold">Suggested fix</h3>
      {applied ? (
        <p role="status">Applied.</p>
      ) : !changes ? (
        !error && <p role="status">Comparing with the live object…</p>
      ) : changes.length === 0 ? (
        <p>The object already matches this patch.</p>
      ) : (
        <>
          <pre tabIndex={0} aria-label="Changed lines" className="max-h-64 overflow-auto rounded border bg-muted/30 p-2">
            {changes.map((c) => (
              <div key={c.at + ':' + c.removed.length}>
                <div className="text-muted-foreground">@@ line {c.at}</div>
                {c.removed.map((line, i) => (
                  <div key={`-${i}`} data-testid="diff-line" className="text-status-error">
                    - {line}
                  </div>
                ))}
                {c.added.map((line, i) => (
                  <div key={`+${i}`} data-testid="diff-line" className="text-status-ok">
                    + {line}
                  </div>
                ))}
              </div>
            ))}
          </pre>
          <GuardedButton size="xs" readOnly={readOnly} disabled={busy} onClick={() => void apply()}>
            Apply
          </GuardedButton>
        </>
      )}
      {error && (
        <p role="alert" className="text-status-error">
          {error}
        </p>
      )}
      <details>
        <summary>kubectl equivalent (uses kubectl’s current context)</summary>
        <pre tabIndex={0} className="overflow-auto rounded border bg-muted/30 p-2">
          {command}
        </pre>
      </details>
      <Button variant="outline" size="xs" onClick={copy}>
        {copied ? 'Copied' : 'Copy'}
      </Button>
      {conflict && (
        <Suspense fallback={null}>
          <ConflictDialog
            objRef={objRef}
            mine={patch}
            rebase={(latest) => keepServerFields(patch, latest)}
            reveal={false}
            onApplied={() => {
              setConflict(false)
              setApplied(true)
            }}
            onDiscard={() => {
              setConflict(false)
              onDiscard?.()
            }}
            onCancel={() => setConflict(false)}
          />
        </Suspense>
      )}
    </div>
  )
}
