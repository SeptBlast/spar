import { Eye, EyeOff, Pencil } from 'lucide-react'
import { useEffect, useState } from 'react'
import { parse, stringify } from 'yaml'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { GuardedButton } from '@/features/actions/GuardedButton'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { record, str } from '../fields'
import { Collapsible } from './Collapsible'

export const PROD_SECRET_TOOLTIP = 'Secret values are hidden on production clusters'

const BINARY = '\u0000binary'

/** decodeSecret turns a base64 Secret value into text, or null when it is not UTF-8 text. */
export function decodeSecret(b64: string): string | null {
  try {
    const bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0))
    return new TextDecoder('utf-8', { fatal: true }).decode(bytes)
  } catch {
    return null
  }
}

/** encodeSecret base64-encodes UTF-8 text for a Secret's data. */
export function encodeSecret(text: string): string {
  let bin = ''
  for (const b of new TextEncoder().encode(text)) bin += String.fromCharCode(b)
  return btoa(bin)
}

const pre = 'max-h-80 overflow-auto rounded border bg-muted/40 p-2 font-mono text-[11px] whitespace-pre-wrap'

/**
 * KeyValueEditor lists a Secret's or ConfigMap's keys with view and edit.
 * ConfigMap values come from the live object. Secret values stay masked
 * until "Show values" (a revealed Get, audited by the backend and refused on
 * production clusters, where the controls are disabled); a Secret key can be
 * edited once its values are shown. Saving loads the object fresh, changes
 * that one key and Applies it with its resourceVersion, so a concurrent
 * change is reported as a conflict, never overwritten. Read-only clusters
 * cannot edit.
 */
export function KeyValueEditor({
  objRef,
  secret,
  keys,
  values,
}: {
  objRef: ObjectRef
  secret: boolean
  keys: string[]
  /** ConfigMap values (Secret values are loaded on demand). */
  values?: Record<string, string>
}) {
  const t = useTransport()
  const { readOnly, production } = useClusterGuards(objRef.cluster)
  const hiddenHere = secret && production
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null)
  const [editing, setEditing] = useState<{ key: string; text: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const refKey = JSON.stringify(objRef)

  // Another object, or the cluster turned production: drop revealed values.
  useEffect(() => {
    setRevealed(null)
    setEditing(null)
    setError(null)
  }, [refKey, hiddenHere])

  /** Loads the full object, revealed for a Secret. */
  const load = async () => {
    const o = await t.call('Get', objRef, { revealSecret: secret })
    return { obj: record(parse(o?.yaml ?? '')), rv: o?.resourceVersion ?? '' }
  }

  const reveal = async () => {
    setBusy(true)
    setError(null)
    try {
      const { obj } = await load()
      const out: Record<string, string> = {}
      for (const [k, v] of Object.entries(record(obj.data))) out[k] = decodeSecret(str(v)) ?? BINARY
      setRevealed(out)
    } catch (e) {
      setError(toSparError(e).message)
    } finally {
      setBusy(false)
    }
  }

  const valueOf = (k: string): string | null => (secret ? (revealed?.[k] ?? null) : (values?.[k] ?? ''))

  const save = async () => {
    if (!editing) return
    setBusy(true)
    setError(null)
    try {
      const { obj, rv } = await load()
      const data = { ...record(obj.data), [editing.key]: secret ? encodeSecret(editing.text) : editing.text }
      await t.call('Apply', objRef, stringify({ ...obj, data }), rv)
      if (secret) setRevealed((r) => (r ? { ...r, [editing.key]: editing.text } : r))
      setEditing(null)
    } catch (e) {
      const err = toSparError(e)
      setError(err.code === 'conflict' ? 'Changed on the server since it was loaded. Open the key again and retry.' : err.message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="grid gap-2">
      {secret && keys.length > 0 && (
        <div className="flex items-center gap-2">
          {revealed ? (
            <Button size="xs" variant="outline" onClick={() => setRevealed(null)}>
              <EyeOff aria-hidden />
              Hide values
            </Button>
          ) : (
            <Button
              size="xs"
              variant="outline"
              disabled={hiddenHere || busy}
              title={hiddenHere ? PROD_SECRET_TOOLTIP : 'Show the decoded values (audited)'}
              onClick={() => void reveal()}
            >
              <Eye aria-hidden />
              Show values
            </Button>
          )}
          {hiddenHere && <span className="text-muted-foreground">{PROD_SECRET_TOOLTIP}.</span>}
        </div>
      )}
      {error && (
        <p role="alert" className="text-status-error">
          {error}
        </p>
      )}
      <ul className="grid gap-2" aria-label="Keys">
        {keys.map((k) => {
          const v = valueOf(k)
          const binary = v === BINARY
          const isEditing = editing?.key === k
          const long = !!v && !binary && (v.length > 400 || v.split('\n').length > 12)
          const blocked = hiddenHere
            ? PROD_SECRET_TOOLTIP
            : binary
              ? 'Binary value: edit it in the YAML tab'
              : v === null
                ? 'Show values to edit'
                : undefined
          return (
            <li key={k} className="grid gap-1">
              <span className="flex items-center gap-2">
                <span className="font-mono font-semibold">{k}</span>
                {!isEditing && (
                  <GuardedButton
                    size="icon-xs"
                    variant="ghost"
                    readOnly={readOnly}
                    disabled={!!blocked || busy}
                    aria-label={`Edit ${k}`}
                    title={readOnly ? undefined : (blocked ?? `Edit ${k}`)}
                    onClick={() => {
                      setError(null)
                      setEditing({ key: k, text: v ?? '' })
                    }}
                  >
                    <Pencil aria-hidden />
                  </GuardedButton>
                )}
              </span>
              {isEditing ? (
                <form
                  className="grid gap-1"
                  onSubmit={(e) => {
                    e.preventDefault()
                    void save()
                  }}
                >
                  <textarea
                    aria-label={`Value of ${k}`}
                    autoFocus
                    rows={Math.min(12, Math.max(2, editing.text.split('\n').length))}
                    value={editing.text}
                    onChange={(e) => setEditing({ key: k, text: e.target.value })}
                    className="rounded border border-input bg-transparent p-1.5 font-mono text-[11px] outline-none focus-visible:border-ring"
                  />
                  <span className="flex gap-1">
                    <Button type="submit" size="xs" disabled={busy}>
                      Save
                    </Button>
                    <Button type="button" size="xs" variant="outline" onClick={() => setEditing(null)}>
                      Cancel
                    </Button>
                  </span>
                </form>
              ) : v === null ? (
                <span className="font-mono text-muted-foreground" aria-label="Hidden value">
                  ••••••••
                </span>
              ) : binary ? (
                <span className="text-muted-foreground">binary value</span>
              ) : long ? (
                <Collapsible label={`${v.split('\n').length} lines, ${v.length} characters`}>
                  <pre className={pre}>{v}</pre>
                </Collapsible>
              ) : (
                <pre className={pre}>{v}</pre>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}
