import { Eye, LoaderCircle, Save } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { ExplainAction } from '@/features/ai/ExplainAction'
import { PROD_SECRET_TOOLTIP, useClusterGuards } from '@/features/actions/useClusterGuards'
import { isSecretRef } from '@/features/details/useObjectSubscription'
import { Editor, monaco } from '@/lib/monaco'
import { isCancelled, toSparError } from '@/transport/transport'
import type { KubeObject, ObjectRef } from '@/transport/types'
import { ConflictDialog } from './ConflictDialog'
import { sameRef, useEditorDraft } from './draft'
import { setLeaveGuard } from './leaveGuard'
import { SchemaProblems } from './SchemaProblems'
import { useEditorTheme } from './theme'
import { useYamlValidation } from './useYamlValidation'

interface YamlEditorProps {
  objRef: ObjectRef
  /** resourceVersion of the latest `object` event, null before the first. */
  serverRV: string | null
  /** The object was deleted on the server: no more saves. */
  deleted: boolean
  readOnly: boolean
  /** Asks the AI about a field path, "" for the document; unset offers nothing. */
  onExplain?(path: string): void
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
 *   user's text, also when the edits were typed while the reload was in
 *   flight.
 * - With unsaved edits, leaving the editor asks first (see leaveGuard). The
 *   editor is read-only while a save is in flight.
 * - A `conflict` on Save opens the ConflictDialog.
 * - Secrets load masked and read-only. "Reveal" re-fetches with
 *   revealSecret after a confirm click and then allows editing. Revealed
 *   values live in this component's state only: the panel remounts the
 *   editor per selection, so closing or changing the selection re-masks,
 *   and so does the cluster turning read-only or production. Reveal is
 *   disabled on both (the backend refuses it on production).
 */
export function YamlEditor({ objRef, serverRV, deleted, readOnly, onExplain }: YamlEditorProps) {
  const transport = useTransport()
  const theme = useEditorTheme()
  const secret = isSecretRef(objRef)
  const { production } = useClusterGuards(objRef.cluster)
  const hidden = secret && production ? PROD_SECRET_TOOLTIP : undefined

  const [base, setBase] = useState<Base | null>(null)
  const [text, setText] = useState('')
  const [revealed, setRevealed] = useState(false)
  const [confirmReveal, setConfirmReveal] = useState(false)
  const [serverChanged, setServerChanged] = useState(false)
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [conflict, setConflict] = useState<string | null>(null)

  const dirty = base !== null && text !== base.yaml

  // The editor text as of the last keystroke or load, for async callers.
  const textRef = useRef('')
  // Guards against a stale Get overwriting a newer load.
  const loadSeq = useRef(0)

  const loadObject = useCallback((obj: KubeObject) => {
    loadSeq.current++
    textRef.current = obj.yaml
    setBase({ yaml: obj.yaml, rv: obj.resourceVersion })
    setText(obj.yaml)
    setServerChanged(false)
  }, [])

  const fetchYaml = useCallback(
    async (reveal: boolean, keepEdits = false) => {
      const seq = ++loadSeq.current
      const before = textRef.current
      try {
        const obj = await transport.call('Get', objRef, { revealSecret: reveal })
        if (seq !== loadSeq.current || !obj) return false
        // An automatic reload never replaces text typed since it started.
        if (keepEdits && textRef.current !== before) {
          setServerChanged(true)
          return false
        }
        loadObject(obj)
        setError(null)
        return true
      } catch (e) {
        if (seq !== loadSeq.current) return false
        // A suggestion for an object that would not load is not kept.
        const { draft, clear } = useEditorDraft.getState()
        if (draft && sameRef(draft.ref, objRef)) clear()
        setError(toSparError(e).message)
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

  // A suggested change (Security Center) lands as unsaved edits; Save goes
  // through Apply as for typed ones.
  const draft = useEditorDraft((s) => s.draft)
  const loadFailed = !base && !!error
  // A suggestion for an object whose load failed tries the load again.
  useEffect(() => {
    if (loadFailed && draft && sameRef(draft.ref, objRef)) void fetchYaml(false)
    // Only a new draft retries: a second failure drops it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [draft])
  useEffect(() => {
    if (!base || !draft || !sameRef(draft.ref, objRef)) return
    useEditorDraft.getState().clear()
    if (textRef.current !== base.yaml) {
      setError('The suggested fix was not loaded: save or discard your changes, then open it again.')
      return
    }
    textRef.current = draft.yaml
    setText(draft.yaml)
    // Save is checked against the version the fix was made from.
    if (draft.resourceVersion !== base.rv) {
      setBase({ yaml: base.yaml, rv: draft.resourceVersion })
      setServerChanged(true)
    }
  }, [draft, base, objRef])

  // A server-side change: reload when clean, flag it when dirty.
  useEffect(() => {
    if (!base || serverRV === null || serverRV === base.rv || deleted) return
    if (dirty) setServerChanged(true)
    else void fetchYaml(revealed, true)
    // Only a new server RV triggers this; edits alone must not reload.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverRV])

  // A revealed Secret is re-masked the moment the cluster turns read-only
  // or production:
  // nothing revealed renders from that render on (`masking`), and the
  // effect drops the revealed text and loads the masked version.
  const masking = secret && revealed && (readOnly || production)
  useEffect(() => {
    if (!masking) return
    setRevealed(false)
    setConflict(null)
    setBase(null)
    setText('')
    textRef.current = ''
    void fetchYaml(false)
  }, [masking, fetchYaml])

  // What the user was about to do when the dirty editor stopped them.
  const [pendingLeave, setPendingLeave] = useState<(() => void) | null>(null)
  const unguard = useRef<(() => void) | null>(null)
  useLayoutEffect(() => {
    if (!dirty) return
    const remove = setLeaveGuard((proceed) => setPendingLeave(() => proceed))
    unguard.current = remove
    return () => {
      remove()
      setPendingLeave(null)
    }
  }, [dirty])

  const discardAndLeave = () => {
    const proceed = pendingLeave
    if (!proceed || !base) return
    // Unregister first: `proceed` goes through the guarded actions again.
    unguard.current?.()
    setPendingLeave(null)
    textRef.current = base.yaml
    setText(base.yaml)
    // The editor may stay mounted (tab change): don't leave stale YAML.
    if (serverChanged) void fetchYaml(revealed)
    proceed()
  }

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
      else if (!isCancelled(err)) setError(err.message)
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

  // Markers in the editor and a list below it, for edits only: opening the
  // tab or a reload from the server asks nothing. Save stays available.
  const [editor, setEditor] = useState<monaco.editor.IStandaloneCodeEditor | null>(null)
  const validation = useYamlValidation(objRef.cluster, dirty && !masking ? text : null)
  useEffect(() => {
    const model = editor?.getModel()
    if (!model) return
    monaco.editor.setModelMarkers(
      model,
      'spar-schema',
      (validation?.markers ?? []).map((m) => ({
        startLineNumber: m.line,
        startColumn: m.column,
        endLineNumber: m.line,
        endColumn: m.endColumn,
        severity: m.severity === 'error' ? monaco.MarkerSeverity.Error : monaco.MarkerSeverity.Warning,
        message: m.message,
      })),
    )
  }, [editor, validation])

  const editorReadOnly = readOnly || deleted || saving || (secret && !revealed)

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
            reason={hidden}
            disabled={deleted}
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

      {confirmReveal && !readOnly && !hidden && (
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
          <Button size="xs" variant="outline" disabled={saving} onClick={() => void fetchYaml(revealed)}>
            Discard mine
          </Button>
        </div>
      )}

      {pendingLeave && (
        <div role="alert" className="flex items-center gap-2 border-b bg-status-warn/10 px-2 py-1.5 text-xs">
          <span className="flex-1">The YAML has unsaved changes.</span>
          <Button size="xs" variant="outline" onClick={() => setPendingLeave(null)}>
            Keep editing
          </Button>
          <Button size="xs" variant="destructive" disabled={saving} onClick={discardAndLeave}>
            Discard changes
          </Button>
        </div>
      )}

      {error && (
        <div className="flex items-center gap-2 border-b px-2 py-1.5 text-xs">
          <p role="alert" className="flex-1 text-status-error">
            {error}
          </p>
          {loadFailed && (
            <Button size="xs" variant="outline" onClick={() => void fetchYaml(false)}>
              Retry
            </Button>
          )}
        </div>
      )}

      {editor && onExplain && <ExplainAction editor={editor} onExplain={onExplain} />}

      <div className="min-h-0 flex-1">
        {base && !masking ? (
          <Editor
            value={text}
            language="yaml"
            theme={theme}
            onMount={setEditor}
            onChange={(v) => {
              textRef.current = v ?? ''
              setText(v ?? '')
            }}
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

      {validation && !masking && (
        <SchemaProblems
          validation={validation}
          onShow={(m) => {
            editor?.revealLineInCenter(m.line)
            editor?.setPosition({ lineNumber: m.line, column: m.column })
            editor?.focus()
          }}
        />
      )}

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
