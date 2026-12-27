import { useEffect, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useEditorTheme } from '@/features/editor/theme'
import { Editor } from '@/lib/monaco'
import { isCancelled, toSparError } from '@/transport/transport'

const basename = (p: string) => p.split(/[\\/]/).pop() ?? p

/**
 * KubeconfigEditor edits one configured kubeconfig file in Monaco (spec
 * §6.7). The backend validates on save: an invalid file is refused with the
 * parse error shown inline, and the text stays as typed. A valid save keeps
 * the previous file as <name>.bak and reloads the cluster list.
 */
export function KubeconfigEditor({ path, onDirtyChange }: { path: string; onDirtyChange?(dirty: boolean): void }) {
  const t = useTransport()
  const theme = useEditorTheme()
  const [base, setBase] = useState<string | null>(null)
  const [text, setText] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [saved, setSaved] = useState(false)
  const [busy, setBusy] = useState(false)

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
    } catch (e) {
      setError(isCancelled(e) ? null : toSparError(e).message)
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
          Saved. A backup was kept as {basename(path)}.bak
        </p>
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
