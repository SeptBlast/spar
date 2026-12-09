import { Eye, LoaderCircle, Save } from 'lucide-react'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { PROD_SECRET_TOOLTIP } from '@/features/details/overviews/KeyValueEditor'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { isSecretRef } from '@/features/details/useObjectSubscription'
import { Editor } from '@/lib/monaco'
import { toSparError } from '@/transport/transport'
import type { KubeObject, ObjectRef } from '@/transport/types'
import { ConflictDialog } from './ConflictDialog'
import { useEditorTheme } from './theme'

interface YamlEditorProps {
  objRef: ObjectRef
  /** resourceVersion of the latest `object` event, null before the first. */
  serverRV: string | null
  /** The object was deleted on the server: no more saves. */
  deleted: boolean
  readOnly: boolean
}

/** What the editor last loaded or saved: its text and base resourceVersion. */
interface Base {
  yaml: string
  rv: string
}

/**
 * YamlEditor edits one object's YAML in Monaco (spec §6.4).
 *
 * - The base resourceVersion is the RV of the YAML as last loaded or saved;
 *   Save calls Apply(ref, text, baseRV).
 * - An `object` event with a different RV reloads the YAML when there are no
 *   local edits; with local edits it shows "Changed on server" and keeps the
 *   user's text.
 * - A `conflict` on Save opens the ConflictDialog.
 * - Secrets load masked and read-only. "Reveal" re-fetches with
 *   revealSecret after a confirm click and then allows editing. Revealed
 *   values live in this component's state only: the panel remounts the
 *   editor per selection, so closing or changing the selection re-masks,
 *   and so does the cluster turning read-only.
 */
export function YamlEditor({ objRef, serverRV, deleted, readOnly }: YamlEditorProps) {
  const transport = useTransport()
  const theme = useEditorTheme()
  const secret = isSecretRef(objRef)
  // The backend refuses to reveal Secrets on production clusters.
  const { production } = useClusterGuards(objRef.cluster)

  const [base, setBase] = useState<Base | null>(null)
  const [text, setText] = useState('')
  const [revealed, setRevealed] = useState(false)
  const [confirmReveal, setConfirmReveal] = useState(false)
  const [serverChanged, setServerChanged] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [conflict, setConflict] = useState<string | null>(null)

  const dirty = base !== null && text !== base.yaml

  const loadObject = useCallback((obj: KubeObject) => {
    setBase({ yaml: obj.yaml, rv: obj.resourceVersion })
    setText(obj.yaml)
    setServerChanged(false)
  }, [])

  // Guards against a stale Get overwriting a newer load.
  const loadSeq = useRef(0)
  const fetchYaml = useCallback(
    async (reveal: boolean) => {
      const seq = ++loadSeq.current
      try {
        const obj = await transport.call('Get', objRef, { revealSecret: reveal })
        if (seq !== loadSeq.current || !obj) return false
        loadObject(obj)
        setError(null)
        return true
      } catch (e) {
        if (seq === loadSeq.current) setError(toSparError(e).message)
        return false
      }
    },
    [transport, objRef, loadObject],
  )

  useEffect(() => {
    const seq = loadSeq
    void fetchYaml(false)
    return () => {
      seq.current++
    }
  }, [fetchYaml])

  // A server-side change: reload when clean, flag it when dirty.
  useEffect(() => {
    if (!base || serverRV === null || serverRV === base.rv || deleted) return
    if (dirty) setServerChanged(true)
    else void fetchYaml(revealed)
    // Only a new server RV triggers this; edits alone must not reload.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverRV])

  // A revealed Secret is re-masked the moment the cluster turns read-only:
  // nothing revealed renders from that render on (`masking`), and the
  // effect drops the revealed text and loads the masked version.
  const masking = secret && revealed && readOnly
  useEffect(() => {
    if (!masking) return
    setRevealed(false)
    setConflict(null)
    setBase(null)
    setText('')
    void fetchYaml(false)
  }, [masking, fetchYaml])

  const save = async () => {
    if (!base) return
    setSaving(true)
    setError(null)
    try {
      const saved = await transport.call('Apply', objRef, text, base.rv)
      if (saved) afterSave(saved)
    } catch (e) {
      const err = toSparError(e)
      if (err.code === 'conflict') setConflict(text)
      else setError(err.message)
    } finally {
      setSaving(false)
    }
  }

  // Apply returns the object masked; a revealed Secret goes back to masked.
  const afterSave = (saved: KubeObject) => {
    loadObject(saved)
    if (secret) setRevealed(false)
  }

  const reveal = async () => {
    setConfirmReveal(false)
    if (await fetchYaml(true)) setRevealed(true)
  }

  const editorReadOnly = readOnly || deleted || (secret && !revealed)

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-9 shrink-0 items-center gap-2 border-b px-2 text-xs">
        <GuardedButton
          size="xs"
          readOnly={readOnly}
          disabled={!dirty || deleted || saving}
          onClick={() => void save()}
        >
          {saving ? <LoaderCircle className="animate-spin" aria-hidden /> : <Save aria-hidden />}
          Save
        </GuardedButton>
        {secret && !revealed && (
          <GuardedButton
            size="xs"
            variant="outline"
            readOnly={readOnly}
            disabled={deleted || production}
            title={production ? PROD_SECRET_TOOLTIP : undefined}
            onClick={() => setConfirmReveal(true)}
          >
            <Eye aria-hidden />
            Reveal
          </GuardedButton>
        )}
        {secret && revealed && !masking && <span className="text-status-warn">Secret values are visible</span>}
        {dirty && !serverChanged && <span className="text-muted-foreground">Unsaved changes</span>}
        {base && <span className="ml-auto text-muted-foreground">rv {base.rv}</span>}
      </div>

      {confirmReveal && (
        <div role="group" aria-label="Reveal secret values" className="flex items-center gap-2 border-b bg-status-warn/10 px-2 py-1.5 text-xs">
          <span className="flex-1">Show this Secret's values in plain text?</span>
          <Button size="xs" variant="outline" onClick={() => setConfirmReveal(false)}>
            Cancel
          </Button>
          <Button size="xs" onClick={() => void reveal()}>
            Show values
          </Button>
        </div>
      )}

      {serverChanged && !deleted && (
        <div role="status" className="flex items-center gap-2 border-b bg-status-warn/10 px-2 py-1.5 text-xs">
          <span className="flex-1 font-medium">Changed on server</span>
          <span className="text-muted-foreground">Saving will show the differences.</span>
          <Button size="xs" variant="outline" onClick={() => void fetchYaml(revealed)}>
            Discard mine
          </Button>
        </div>
      )}

      {error && (
        <p role="alert" className="border-b px-2 py-1.5 text-xs text-status-error">
          {error}
        </p>
      )}

      <div className="min-h-0 flex-1">
        {base && !masking ? (
          <Editor
            value={text}
            language="yaml"
            theme={theme}
            onChange={(v) => setText(v ?? '')}
            options={{
              readOnly: editorReadOnly,
              automaticLayout: true,
              minimap: { enabled: false },
              scrollBeyondLastLine: false,
              fontSize: 12,
              tabSize: 2,
            }}
          />
        ) : (
          !error && <p className="p-3 text-xs text-muted-foreground">Loading YAML…</p>
        )}
      </div>

      {conflict !== null && !masking && (
        <ConflictDialog
          objRef={objRef}
          mine={conflict}
          reveal={revealed}
          deleted={deleted}
          onApplied={(saved) => {
            setConflict(null)
            afterSave(saved)
          }}
          onDiscard={(latest) => {
            setConflict(null)
            loadObject(latest)
          }}
          onCancel={() => setConflict(null)}
        />
      )}
    </div>
  )
}
