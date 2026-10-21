import { Copy, FileText, Pencil, SquareTerminal, Terminal, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import type { ObjectRef } from '@/transport/types'
import { kubectlGetCommand } from './podFormat'

/** Tooltips while the bottom dock (Task 21) does not exist. */
export const LOGS_DOCK_TOOLTIP = 'Logs dock arrives in Task 21'
export const SHELL_DOCK_TOOLTIP = 'Shell dock arrives in Task 21'

interface WailsClipboard {
  runtime?: { ClipboardSetText?(text: string): Promise<boolean> }
}

/**
 * writeClipboard copies text with the clipboard API, or with the Wails
 * runtime when the webview has no clipboard API. It rejects (or throws)
 * when neither is available or the copy is refused.
 */
function writeClipboard(text: string): Promise<unknown> {
  const clip = typeof navigator !== 'undefined' ? navigator.clipboard : undefined
  if (clip?.writeText) return clip.writeText(text)
  const runtime = (globalThis as unknown as WailsClipboard).runtime
  if (runtime?.ClipboardSetText) {
    return runtime.ClipboardSetText(text).then((ok) => (ok === false ? Promise.reject(new Error('clipboard refused')) : ok))
  }
  return Promise.reject(new Error('no clipboard'))
}

interface DetailActionsProps {
  objRef: ObjectRef
  readOnly: boolean
  /** The object was deleted on the server. */
  deleted: boolean
  /** Switch the panel to the YAML tab. */
  onEdit(): void
  /** Open the guarded delete confirmation. */
  onDelete(): void
  /** Open the logs dock; absent until the dock exists (Task 21). */
  onLogs?(): void
  /** Open a shell in the dock; absent until the dock exists (Task 21). */
  onShell?(): void
}

/**
 * DetailActions is the detail panel's header action bar (spec §6.6): Logs
 * and Shell (pods only), Edit, Delete, Copy name and Copy kubectl command.
 * Mutating actions honour the read-only tag; Delete's production rule is in
 * the confirmation dialog. Copies use the clipboard API and carry only the
 * name and the command, never object content.
 */
export function DetailActions({ objRef, readOnly, deleted, onEdit, onDelete, onLogs, onShell }: DetailActionsProps) {
  const store = useClusterStore()
  const context = useStore(store, (s) => s.clusters.find((c) => c.id === objRef.cluster)?.name ?? '')
  const pod = objRef.gvr.group === '' && objRef.gvr.resource === 'pods'
  const [copied, setCopied] = useState<string | null>(null)

  useEffect(() => {
    if (copied === null) return
    const t = setTimeout(() => setCopied(null), 2000)
    return () => clearTimeout(t)
  }, [copied])

  const copy = (text: string, what: string) => {
    let done: Promise<unknown>
    try {
      done = writeClipboard(text)
    } catch (e) {
      // Some WebKit builds throw synchronously instead of rejecting.
      done = Promise.reject(e)
    }
    done.then(
      () => setCopied(`Copied ${what}`),
      () => setCopied('Copy failed'),
    )
  }

  return (
    <div role="toolbar" aria-label="Actions" className="flex shrink-0 flex-wrap items-center gap-1 border-b px-2 py-1">
      {pod && (
        <span className="inline-flex" title={onLogs ? undefined : LOGS_DOCK_TOOLTIP}>
          <Button variant="ghost" size="xs" disabled={!onLogs} onClick={onLogs}>
            <FileText aria-hidden />
            Logs
          </Button>
        </span>
      )}
      {pod && (
        <span className="inline-flex" title={readOnly ? READ_ONLY_TOOLTIP : onShell ? undefined : SHELL_DOCK_TOOLTIP}>
          <Button variant="ghost" size="xs" disabled={readOnly || deleted || !onShell} onClick={onShell}>
            <SquareTerminal aria-hidden />
            Shell
          </Button>
        </span>
      )}
      <GuardedButton variant="ghost" size="xs" readOnly={readOnly} disabled={deleted} onClick={onEdit}>
        <Pencil aria-hidden />
        Edit
      </GuardedButton>
      <GuardedButton
        variant="ghost"
        size="xs"
        className="text-status-error"
        readOnly={readOnly}
        disabled={deleted}
        onClick={onDelete}
      >
        <Trash2 aria-hidden />
        Delete
      </GuardedButton>
      <Button variant="ghost" size="xs" onClick={() => copy(objRef.name, 'name')}>
        <Copy aria-hidden />
        Copy name
      </Button>
      <Button
        variant="ghost"
        size="xs"
        aria-label="Copy kubectl command"
        title={kubectlGetCommand(objRef, context)}
        onClick={() => copy(kubectlGetCommand(objRef, context), 'kubectl command')}
      >
        <Terminal aria-hidden />
        Copy kubectl
      </Button>
      {copied && (
        <span role="status" className="ml-1 text-xs text-muted-foreground">
          {copied}
        </span>
      )}
    </div>
  )
}
