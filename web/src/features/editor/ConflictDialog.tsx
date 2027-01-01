import { useCallback, useEffect, useState } from 'react'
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
import { DiffEditor } from '@/lib/monaco'
import { isCancelled, toSparError } from '@/transport/transport'
import type { KubeObject, ObjectRef } from '@/transport/types'
import { useEditorTheme } from './theme'
import { useDiffModelDisposal } from './useDiffModelDisposal'

interface ConflictDialogProps {
  objRef: ObjectRef
  /** The user's unsaved YAML. */
  mine: string
  /** What of mine goes onto this server version; unset means all of it, as it is. */
  rebase?(latest: string): string
  /** Fetch the server version with Secret values revealed (the editor shows them). */
  reveal: boolean
  /** The object was deleted on the server: neither action can apply. */
  deleted?: boolean
  /** Mine was applied on top of the latest version. */
  onApplied(obj: KubeObject): void
  /** Mine was dropped; load this server version. */
  onDiscard(obj: KubeObject): void
  onCancel(): void
}

/**
 * ConflictDialog resolves a Save that hit a 409 (spec §6.4): a Monaco diff
 * with the user's text on the left and the latest server YAML (via Get) on
 * the right. "Re-apply mine on latest" applies the user's text with the
 * latest resourceVersion; if the server moved again it re-fetches and asks
 * again. "Discard mine" loads the server version into the editor. Once the
 * object is deleted both actions are disabled and the dialog says so.
 */
export function ConflictDialog({ objRef, mine, rebase, reveal, deleted = false, onApplied, onDiscard, onCancel }: ConflictDialogProps) {
  const transport = useTransport()
  const theme = useEditorTheme()
  const [latest, setLatest] = useState<KubeObject | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const text = latest && rebase ? rebase(latest.yaml) : mine

  const keepModels = useDiffModelDisposal()

  const fetchLatest = useCallback(async () => {
    const obj = await transport.call('Get', objRef, { revealSecret: reveal })
    if (!obj) throw new Error('the object was not returned')
    setLatest(obj)
    return obj
  }, [transport, objRef, reveal])

  useEffect(() => {
    let live = true
    transport.call('Get', objRef, { revealSecret: reveal }).then(
      (obj) => {
        if (!live) return
        if (obj) setLatest(obj)
        else setError('the object was not returned')
      },
      (e: unknown) => live && setError(toSparError(e).message),
    )
    return () => {
      live = false
    }
  }, [transport, objRef, reveal])

  const reapply = async () => {
    if (!latest || deleted) return
    setBusy(true)
    setError(null)
    try {
      const saved = await transport.call('Apply', objRef, text, latest.resourceVersion)
      if (saved) onApplied(saved)
    } catch (e) {
      const err = toSparError(e)
      if (err.code === 'conflict') {
        try {
          await fetchLatest()
          setError('The object changed again on the server. Review the new version and try again.')
        } catch (e2) {
          setError(toSparError(e2).message)
        }
      } else if (!isCancelled(err)) {
        setError(err.message)
      }
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !busy && onCancel()}>
      <DialogContent className="flex h-[80vh] flex-col sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle>{objRef.name} changed on the server</DialogTitle>
          <DialogDescription>
            Left: your version. Right: the latest server version
            {latest ? ` (resourceVersion ${latest.resourceVersion})` : ''}.
          </DialogDescription>
        </DialogHeader>
        <div className="min-h-0 flex-1 overflow-hidden rounded border">
          {latest ? (
            <DiffEditor
              original={text}
              modified={latest.yaml}
              language="yaml"
              theme={theme}
              keepCurrentOriginalModel
              keepCurrentModifiedModel
              onMount={keepModels}
              options={{ readOnly: true, originalEditable: false, renderSideBySide: true, minimap: { enabled: false } }}
            />
          ) : (
            !error && <p className="p-4 text-sm text-muted-foreground">Loading the server version…</p>
          )}
        </div>
        {deleted ? (
          <p role="alert" className="text-sm text-status-error">
            The object was deleted on the server. Copy your changes if you still need them.
          </p>
        ) : (
          error && (
            <p role="alert" className="text-sm text-status-error">
              {error}
            </p>
          )
        )}
        <DialogFooter>
          <Button variant="outline" disabled={busy} onClick={onCancel}>
            Cancel
          </Button>
          <Button variant="outline" disabled={busy || !latest || deleted} onClick={() => latest && onDiscard(latest)}>
            Discard mine
          </Button>
          <Button disabled={busy || !latest || deleted} onClick={() => void reapply()}>
            Re-apply mine on latest
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
