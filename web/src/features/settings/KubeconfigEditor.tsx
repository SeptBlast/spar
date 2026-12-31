import { useEffect, useMemo, useState } from 'react'
import { parse as parseYaml } from 'yaml'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useEditorTheme } from '@/features/editor/theme'
import { Editor } from '@/lib/monaco'
import { useSavedRevision } from '@/features/forwards/forwardStore'
import { isCancelled, toSparError } from '@/transport/transport'

const basename = (p: string) => p.split(/[\\/]/).pop() ?? p

interface FileContext {
  name: string
  namespace: string
}

/** The contexts of a kubeconfig's text; none when it does not parse. */
function contextsOf(text: string): FileContext[] {
  try {
    const list = (parseYaml(text) as { contexts?: unknown } | null)?.contexts
    if (!Array.isArray(list)) return []
    return list.flatMap((c: { name?: unknown; context?: { namespace?: unknown } } | null) =>
      typeof c?.name === 'string'
        ? [{ name: c.name, namespace: typeof c.context?.namespace === 'string' ? c.context.namespace : '' }]
        : [],
    )
  } catch {
    return []
  }
}

type Action = { kind: 'rename' | 'namespace' | 'delete'; context: string; value: string }

/**
 * KubeconfigEditor edits one configured kubeconfig file in Monaco (spec
 * §6.7). The backend validates on save: an invalid file is refused with the
 * parse error shown inline, and the text stays as typed. A valid save keeps
 * the previous file as <name>.bak.<time> and reloads the cluster list.
 *
 * Each context of the file can be renamed, deleted or given a namespace.
 * These edit the file on disk, so they wait for unsaved text to be saved.
 */
export function KubeconfigEditor({
  path,
  onDirtyChange,
  onChanged,
}: {
  path: string
  onDirtyChange?(dirty: boolean): void
  /** The file was changed on disk: contexts, tags or hotbar may differ. */
  /** After a change to the file; renamed when a context got a new name. */
  onChanged?(renamed?: { from: string; to: string }): void
}) {
  const t = useTransport()
  const theme = useEditorTheme()
  const [base, setBase] = useState<string | null>(null)
  const [text, setText] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)
  const [action, setAction] = useState<Action | null>(null)
  const contexts = useMemo(() => contextsOf(base ?? ''), [base])

  useEffect(() => {
    let cancelled = false
    t.call('ReadKubeconfig', path).then(
      (s) => {
        if (cancelled) return
        setBase(s)
        setText(s)
      },
      (e: unknown) => {
        if (!cancelled) setError(toSparError(e).message)
      },
    )
    return () => {
      cancelled = true
    }
  }, [t, path])

  const dirty = base !== null && text !== base
  useEffect(() => onDirtyChange?.(dirty), [dirty, onDirtyChange])

  const save = async () => {
    setBusy(true)
    setSaved(false)
    try {
      await t.call('WriteKubeconfig', path, text)
      setBase(text)
      setError(null)
      setSaved(true)
      onChanged?.()
    } catch (e) {
      setError(isCancelled(e) ? null : toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  const apply = async ({ kind, context, value }: Action) => {
    setBusy(true)
    setSaved(false)
    setError(null)
    try {
      if (kind === 'rename') {
        await t.call('RenameContext', path, context, value)
        // Its saved forwards moved after the cluster list changed.
        useSavedRevision.getState().bump()
      } else if (kind === 'delete') await t.call('DeleteContext', path, context)
      else await t.call('SetContextNamespace', path, context, value)
    } catch (e) {
      // A declined confirmation changed nothing: say nothing.
      if (!isCancelled(e)) setError(toSparError(e).message)
      setBusy(false)
      return
    }
    setAction(null)
    onChanged?.(kind === 'rename' ? { from: context, to: value.trim() } : undefined)
    try {
      const s = await t.call('ReadKubeconfig', path)
      setBase(s)
      setText(s)
      setSaved(true)
    } catch (e) {
      setError(toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-2">
      <div className="flex items-center gap-2 text-xs">
        <span className="truncate font-mono" title={path}>
          {path}
        </span>
        <Button size="xs" className="ml-auto" disabled={busy || base === null || text === base} onClick={() => void save()}>
          Save file
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-xs text-status-error">
          {error}
        </p>
      )}
      {saved && (
        <p role="status" className="text-xs text-muted-foreground">
          Saved. A timestamped backup was kept as {basename(path)}.bak.&lt;time&gt;
        </p>
      )}
      {contexts.length > 0 && (
        <ul aria-label="Contexts" className="grid max-h-32 shrink-0 gap-1 overflow-auto text-xs">
          {contexts.map((c) => (
            <li key={c.name} className="flex flex-wrap items-center gap-1.5">
              <span className="min-w-0 flex-1 truncate font-mono" title={c.name}>
                {c.name}
                {c.namespace && <span className="text-muted-foreground"> · {c.namespace}</span>}
              </span>
              <Button
                size="xs"
                variant="ghost"
                aria-label={`Rename ${c.name}`}
                disabled={busy || dirty}
                onClick={() => setAction({ kind: 'rename', context: c.name, value: c.name })}
              >
                Rename
              </Button>
              <Button
                size="xs"
                variant="ghost"
                aria-label={`Set namespace of ${c.name}`}
                disabled={busy || dirty}
                onClick={() => setAction({ kind: 'namespace', context: c.name, value: c.namespace })}
              >
                Namespace
              </Button>
              <Button
                size="xs"
                variant="ghost"
                aria-label={`Delete ${c.name}`}
                disabled={busy || dirty}
                onClick={() => setAction({ kind: 'delete', context: c.name, value: '' })}
              >
                Delete
              </Button>
            </li>
          ))}
        </ul>
      )}
      {dirty && contexts.length > 0 && (
        <p className="text-xs text-muted-foreground">Save the file to rename, delete or edit contexts.</p>
      )}
      {action && !dirty && (
        <form
          className="flex items-center gap-2 rounded border p-2 text-xs"
          onSubmit={(e) => {
            e.preventDefault()
            void apply(action)
          }}
        >
          {action.kind === 'delete' ? (
            <span className="flex-1">Delete context {action.context}? Its cluster and user entries stay.</span>
          ) : (
            <label className="flex flex-1 items-center gap-2">
              {action.kind === 'rename' ? `New name for ${action.context}` : `Namespace of ${action.context}`}
              <input
                autoFocus
                className="min-w-0 flex-1 rounded border bg-background px-1 py-0.5 font-mono"
                value={action.value}
                onChange={(e) => setAction({ ...action, value: e.target.value })}
              />
            </label>
          )}
          <Button type="button" size="xs" variant="outline" onClick={() => setAction(null)}>
            Back
          </Button>
          <Button
            type="submit"
            size="xs"
            variant={action.kind === 'delete' ? 'destructive' : 'default'}
            disabled={busy || (action.kind === 'rename' && !action.value.trim())}
          >
            {action.kind === 'delete' ? 'Delete context' : 'Apply'}
          </Button>
        </form>
      )}
      <div className="min-h-[280px] flex-1 rounded border">
        {base !== null && (
          <Editor
            value={text}
            language="yaml"
            theme={theme}
            onChange={(v) => {
              setText(v ?? '')
              setSaved(false)
            }}
            options={{ automaticLayout: true, minimap: { enabled: false }, scrollBeyondLastLine: false, fontSize: 12, tabSize: 2 }}
          />
        )}
      </div>
    </div>
  )
}
