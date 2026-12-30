import { Eye, EyeOff, Pencil } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { parse } from 'yaml'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { PROD_SECRET_TOOLTIP, useClusterGuards } from '@/features/actions/useClusterGuards'
import { setLeaveGuard } from '@/features/editor/leaveGuard'
import { toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { record, str } from '../fields'
import { Collapsible } from './Collapsible'
import { decodeSecret, encodeSecret, isBase64, keepLineEndings } from './dataValue'

/**
 * What was read or saved at resourceVersion `rv`. The live object may still
 * be at one of `behind` while the watch catches up; at any other version the
 * object has changed and this is stale.
 */
interface Versioned {
  rv: string
  behind: string[]
}

const current = (v: Versioned, live: string) => v.rv === live || v.behind.includes(live)

/** A revealed Secret value. */
interface Shown extends Versioned {
  b64: string
}

/** ConfigMap values saved here that the live object does not show yet. */
interface Saved extends Versioned {
  values: Map<string, string>
}

const NONE: ReadonlyMap<string, Shown> = new Map()

/** The one key being edited. */
interface Draft {
  key: string
  /** The value as loaded, and as edited: base64 when binary. */
  original: string
  text: string
  binary: boolean
  /** The resourceVersion the value was read at: saving on another conflicts. */
  rv: string
}

interface KeyValueEditorProps {
  objRef: ObjectRef
  secret: boolean
  keys: string[]
  immutable: boolean
  /** ConfigMap values (Secret values are fetched on demand). */
  values?: ReadonlyMap<string, string>
  /** resourceVersion of the live object. */
  resourceVersion?: string | null
}

const pre = 'max-h-80 overflow-auto rounded border bg-muted/40 p-2 font-mono text-[11px] whitespace-pre-wrap break-all'

/**
 * KeyValueEditor lists the data keys of a ConfigMap or Secret and edits one
 * at a time. Secret values stay masked until shown (a revealed Get, audited
 * by the backend and refused on production clusters) and are held only in
 * this component's state: hiding, unmounting, and the cluster turning
 * read-only or production, or a change to the object, drop them. Mount it
 * keyed by object. Saving sends the key with the resourceVersion its value
 * was read at, so a concurrent change is reported as a conflict and nothing
 * is overwritten. Leaving with an edited value asks first (see leaveGuard).
 */
export function KeyValueEditor({ objRef, secret, keys, immutable, values, resourceVersion }: KeyValueEditorProps) {
  const transport = useTransport()
  const { readOnly, production } = useClusterGuards(objRef.cluster)
  const hidden = secret && production ? PROD_SECRET_TOOLTIP : undefined
  const locked = readOnly || hidden !== undefined

  const live = resourceVersion ?? ''

  // Keys such as "constructor" are valid: a Map, not an object.
  const [shownState, setShown] = useState(NONE)
  const [savedState, setSaved] = useState<Saved | null>(null)
  const [draftState, setDraft] = useState<Draft | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Bumped whenever values are dropped, so a late reply does not bring them back.
  const epoch = useRef(0)

  // Nothing revealed renders from the render that locks or sees a newer
  // object; the effects drop it.
  const shown = locked ? NONE : new Map([...shownState].filter(([, v]) => current(v, live)))
  const saved = savedState && current(savedState, live) ? savedState : null
  const draft = locked ? null : draftState

  const dropAll = () => {
    epoch.current++
    setShown(NONE)
    setDraft(null)
  }

  useEffect(() => {
    if (locked) dropAll()
  }, [locked])

  // Forget stale values. Not while busy: the watch can be ahead of a save's reply.
  useEffect(() => {
    if (!busy) setShown((s) => new Map([...s].filter(([, v]) => current(v, live))))
  }, [live, busy])

  const dirty = draft !== null && draft.text !== draft.original

  // What the user was about to do when the edited value stopped them.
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
    if (!pendingLeave) return
    // Unregister first: `pendingLeave` goes through the guarded actions again.
    unguard.current?.()
    setPendingLeave(null)
    setDraft(null)
    pendingLeave()
  }

  /** Fetches the Secret revealed and keeps the value of `only`, or of every key. */
  const reveal = async (only?: string) => {
    const at = epoch.current
    setBusy(true)
    setError(null)
    try {
      const obj = await transport.call('Get', objRef, { revealSecret: true })
      if (at !== epoch.current || !obj) return
      let data: Record<string, unknown>
      try {
        data = record(record(parse(obj.yaml)).data)
      } catch {
        // A parser error quotes the document: don't show it.
        setError('The Secret YAML could not be read')
        return
      }
      const next = new Map<string, Shown>()
      for (const [k, v] of Object.entries(data)) {
        if (only === undefined || k === only) next.set(k, { b64: str(v), rv: obj.resourceVersion, behind: [live] })
      }
      setShown((s) => (only === undefined ? next : new Map([...s, ...next])))
    } catch (e) {
      setError(toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  const hide = (key: string) => {
    epoch.current++
    setShown((s) => new Map([...s].filter(([k]) => k !== key)))
    setDraft((d) => (d?.key === key ? null : d))
  }

  const configValue = (key: string) => saved?.values.get(key) ?? values?.get(key) ?? ''

  const edit = (key: string) => {
    setError(null)
    if (!secret) {
      const v = configValue(key)
      setDraft({ key, original: v, text: v, binary: false, rv: saved?.rv ?? live })
      return
    }
    const s = shown.get(key)
    if (!s) return
    const text = decodeSecret(s.b64)
    const v = text ?? s.b64
    setDraft({ key, original: v, text: v, binary: text === null, rv: s.rv })
  }

  const compact = draft?.binary ? draft.text.replace(/\s/g, '') : ''
  const invalid = !!draft?.binary && !isBase64(compact)

  // The result is reported even if values were hidden meanwhile: hiding only
  // removes entries, and the updates below never add one back.
  const save = async () => {
    if (!draft || invalid) return
    const text = keepLineEndings(draft.original, draft.text)
    const value = !secret ? text : draft.binary ? compact : encodeSecret(text)
    setBusy(true)
    setError(null)
    try {
      const reply = await transport.call('SetDataKey', objRef, draft.key, value, draft.rv)
      if (reply) {
        const rv = reply.resourceVersion
        if (secret) {
          // The other keys are unchanged: what was read at the old version holds at the new.
          setShown(
            (s) =>
              new Map(
                [...s]
                  .filter(([, v]) => v.rv === draft.rv)
                  .map(([k, v]) => [k, { b64: k === draft.key ? value : v.b64, rv, behind: [...v.behind, draft.rv] }]),
              ),
          )
        } else {
          setSaved({
            rv,
            behind: [...(saved?.behind ?? []), draft.rv],
            values: new Map(saved?.values).set(draft.key, value),
          })
        }
      }
      setDraft(null)
    } catch (e) {
      const err = toSparError(e)
      if (err.code === 'conflict') {
        setShown(NONE)
        setSaved(null)
        setError('Changed on the server since it was loaded; nothing was saved. Cancel, then open the value again.')
      } else {
        setError(err.message)
      }
    } finally {
      setBusy(false)
    }
  }

  const anyShown = shown.size > 0
  // A key deleted on the server stays listed while its draft is open.
  const removed = draft && !keys.includes(draft.key) ? draft.key : undefined
  const listed = removed === undefined ? keys : [...keys, removed]

  // The panel may be scrolled elsewhere when a prompt or an error appears.
  const scrollTo = useCallback((el: HTMLElement | null) => el?.scrollIntoView?.({ block: 'nearest' }), [])
  // Beside the edited key while there is one, above the list otherwise.
  const notices = (
    <>
      {pendingLeave && (
        <div ref={scrollTo} role="alert" className="flex items-center gap-2 rounded bg-status-warn/10 px-2 py-1.5">
          <span className="flex-1">The value has unsaved changes.</span>
          <Button type="button" size="xs" variant="outline" onClick={() => setPendingLeave(null)}>
            Keep editing
          </Button>
          <Button type="button" size="xs" variant="destructive" disabled={busy} onClick={discardAndLeave}>
            Discard changes
          </Button>
        </div>
      )}
      {error && (
        <p ref={scrollTo} role="alert" className="text-status-error">
          {error}
        </p>
      )}
    </>
  )

  return (
    <div className="grid gap-2">
      {secret && keys.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <GuardedButton
            size="xs"
            variant="outline"
            readOnly={readOnly}
            reason={hidden}
            disabled={busy}
            onClick={() => void reveal()}
          >
            <Eye aria-hidden />
            Show values
          </GuardedButton>
          {anyShown && (
            <Button size="xs" variant="outline" onClick={dropAll}>
              <EyeOff aria-hidden />
              Hide values
            </Button>
          )}
          <span className="text-muted-foreground">{hidden ? `${hidden}.` : 'Showing a value is written to the audit log.'}</span>
        </div>
      )}
      {!draft && notices}
      <ul className="grid gap-2" aria-label="Keys">
        {listed.map((k) => {
          const revealed = shown.get(k)
          const decoded = secret ? (revealed ? decodeSecret(revealed.b64) : null) : configValue(k)
          const binary = !!revealed && decoded === null
          const text = binary ? revealed.b64 : decoded
          const long = text !== null && (text.length > 400 || text.split('\n').length > 12)
          const why =
            hidden ?? (immutable ? 'Immutable: data cannot be changed' : secret && !revealed ? 'Show the value to edit it' : undefined)
          return (
            <li key={k} className="grid gap-1">
              <span className="flex items-center gap-2">
                <span className="font-mono font-semibold">{k}</span>
                {binary && <span className="text-muted-foreground">binary, shown as base64</span>}
                {k === removed && <span className="text-status-error">removed from the object</span>}
                {secret &&
                  k !== removed &&
                  (revealed ? (
                    <Button size="icon-xs" variant="ghost" aria-label={`Hide ${k}`} title={`Hide ${k}`} onClick={() => hide(k)}>
                      <EyeOff aria-hidden />
                    </Button>
                  ) : (
                    <GuardedButton
                      size="icon-xs"
                      variant="ghost"
                      readOnly={readOnly}
                      reason={hidden}
                      disabled={busy}
                      aria-label={`Show ${k}`}
                      onClick={() => void reveal(k)}
                    >
                      <Eye aria-hidden />
                    </GuardedButton>
                  ))}
                {draft?.key !== k && (
                  <GuardedButton
                    size="icon-xs"
                    variant="ghost"
                    readOnly={readOnly}
                    reason={why}
                    disabled={busy}
                    aria-label={`Edit ${k}`}
                    onClick={() => edit(k)}
                  >
                    <Pencil aria-hidden />
                  </GuardedButton>
                )}
              </span>
              {draft?.key === k ? (
                <form
                  className="grid gap-1"
                  onSubmit={(e) => {
                    e.preventDefault()
                    void save()
                  }}
                >
                  <textarea
                    aria-label={`Value of ${k}${draft.binary ? ' (base64)' : ''}`}
                    aria-invalid={invalid}
                    autoFocus
                    readOnly={busy}
                    spellCheck={false}
                    autoCapitalize="off"
                    autoCorrect="off"
                    rows={Math.min(12, Math.max(2, draft.text.split('\n').length))}
                    value={draft.text}
                    onChange={(e) => setDraft({ ...draft, text: e.target.value })}
                    className="rounded border border-input bg-transparent p-1.5 font-mono text-[11px] outline-none focus-visible:border-ring"
                  />
                  {invalid && <span className="text-status-error">Not valid base64</span>}
                  {notices}
                  <span className="flex gap-1">
                    <Button type="submit" size="xs" disabled={busy || invalid}>
                      Save
                    </Button>
                    <Button type="button" size="xs" variant="outline" onClick={() => setDraft(null)}>
                      Cancel
                    </Button>
                  </span>
                </form>
              ) : text === null ? (
                <span className="font-mono text-muted-foreground" aria-label="Hidden value">
                  ••••••••
                </span>
              ) : long ? (
                <Collapsible label={`${text.split('\n').length} lines, ${text.length} characters`}>
                  <pre className={pre}>{text}</pre>
                </Collapsible>
              ) : (
                <pre className={pre}>{text}</pre>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}
