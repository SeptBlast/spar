import { Bug, Copy, FileText, Logs, Pencil, ShieldAlert, SquareTerminal, Terminal, Trash2 } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useDockStore } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useActionRequest } from '@/features/actions/actionStore'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { NODE_SHELL_DISABLED, useNodeShellEnabled } from '@/features/actions/useClusterGuards'
import { actionsFor, WORKLOAD_ACTIONS } from '@/features/actions/workloadActions'
import { hasMultiLogs, isNodes, MULTI_LOGS_LABEL, workloadSource } from '@/features/shells/kinds'
import type { ObjectRef } from '@/transport/types'
import { kubectlGetCommand } from './podFormat'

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
  /** Open the pod's logs in the dock. */
  onLogs(): void
  /** Open a shell in the pod in the dock. */
  onShell(): void
}

/**
 * DetailActions is the detail panel's header action bar (spec §6.6): Logs
 * and Shell (pods only), Edit, Delete, the kind's workload and node actions,
 * Logs (all pods) for workloads and Services, Debug for pods, a node shell
 * for nodes, Copy name and Copy kubectl command.
 * Mutating actions honour the read-only tag; Delete's production rule is in
 * the confirmation dialog. Copies use the clipboard API and carry only the
 * name and the command, never object content.
 */
export function DetailActions({ objRef, readOnly, deleted, onEdit, onDelete, onLogs, onShell }: DetailActionsProps) {
  const store = useClusterStore()
  const context = useStore(store, (s) => s.clusters.find((c) => c.id === objRef.cluster)?.name ?? '')
  const pod = objRef.gvr.group === '' && objRef.gvr.resource === 'pods'
  const [copied, setCopied] = useState<string | null>(null)
  const dock = useDockStore()
  const nodeShell = useNodeShellEnabled(objRef.cluster)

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
    // Icon-only actions: the tooltip (title) and the accessible name say what
    // each does; a read-only cluster's tooltip on guarded ones says why not.
    <div role="toolbar" aria-label="Actions" className="flex shrink-0 flex-wrap items-center gap-0.5 border-b px-2 py-1">
      {pod && (
        <Button variant="ghost" size="icon-xs" aria-label="Logs" title="Logs (L)" onClick={onLogs}>
          <FileText aria-hidden />
        </Button>
      )}
      {pod && (
        <GuardedButton
          variant="ghost"
          size="icon-xs"
          aria-label="Shell"
          title={readOnly ? undefined : 'Shell (S)'}
          readOnly={readOnly}
          disabled={deleted}
          onClick={onShell}
        >
          <SquareTerminal aria-hidden />
        </GuardedButton>
      )}
      {pod && (
        <GuardedButton
          variant="ghost"
          size="icon-xs"
          aria-label="Debug"
          title={readOnly ? undefined : 'Debug container…'}
          readOnly={readOnly}
          disabled={deleted}
          onClick={() => useActionRequest.getState().open('debug', [objRef])}
        >
          <Bug aria-hidden />
        </GuardedButton>
      )}
      {hasMultiLogs(objRef.gvr) && (
        <Button
          variant="ghost"
          size="icon-xs"
          aria-label={MULTI_LOGS_LABEL}
          title={MULTI_LOGS_LABEL}
          disabled={deleted}
          onClick={() => void dock.getState().openMultiLogs(objRef, workloadSource(objRef))}
        >
          <Logs aria-hidden />
        </Button>
      )}
      {isNodes(objRef.gvr) && (
        // A disabled button gets no pointer events: the reason sits on the wrapper.
        <span className="inline-flex" title={!readOnly && !nodeShell ? NODE_SHELL_DISABLED : undefined}>
          <GuardedButton
            variant="ghost"
            size="icon-xs"
            aria-label="Shell"
            aria-description={!nodeShell ? NODE_SHELL_DISABLED : undefined}
            title={readOnly || !nodeShell ? undefined : 'Privileged node shell'}
            readOnly={readOnly}
            disabled={deleted || !nodeShell}
            onClick={() => void dock.getState().openNodeShell(objRef)}
          >
            <ShieldAlert aria-hidden />
          </GuardedButton>
        </span>
      )}
      <GuardedButton
        variant="ghost"
        size="icon-xs"
        aria-label="Edit"
        title={readOnly ? undefined : 'Edit YAML (E)'}
        readOnly={readOnly}
        disabled={deleted}
        onClick={onEdit}
      >
        <Pencil aria-hidden />
      </GuardedButton>
      <GuardedButton
        variant="ghost"
        size="icon-xs"
        className="text-status-error"
        aria-label="Delete"
        title={readOnly ? undefined : 'Delete… (⌃D)'}
        readOnly={readOnly}
        disabled={deleted}
        onClick={onDelete}
      >
        <Trash2 aria-hidden />
      </GuardedButton>
      {actionsFor(objRef.gvr).map((a) => {
        const { label, icon: Icon } = WORKLOAD_ACTIONS[a]
        return (
          <GuardedButton
            key={a}
            variant="ghost"
            size="icon-xs"
            aria-label={label}
            title={readOnly ? undefined : label}
            readOnly={readOnly}
            disabled={deleted}
            onClick={() => useActionRequest.getState().open(a, [objRef])}
          >
            <Icon aria-hidden />
          </GuardedButton>
        )
      })}
      <span aria-hidden className="mx-1 h-4 w-px bg-border" />
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label="Copy name"
        title={`Copy name: ${objRef.name}`}
        onClick={() => copy(objRef.name, 'name')}
      >
        <Copy aria-hidden />
      </Button>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label="Copy kubectl command"
        title={`Copy: ${kubectlGetCommand(objRef, context)}`}
        onClick={() => copy(kubectlGetCommand(objRef, context), 'kubectl command')}
      >
        <Terminal aria-hidden />
      </Button>
      {copied && (
        <span role="status" className="ml-1 text-xs text-muted-foreground">
          {copied}
        </span>
      )}
    </div>
  )
}
