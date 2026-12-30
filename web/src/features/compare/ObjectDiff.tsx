import { useEffect, useState } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { useEditorTheme } from '@/features/editor/theme'
import { useDiffModelDisposal } from '@/features/editor/useDiffModelDisposal'
import { DiffEditor } from '@/lib/monaco'
import { toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { normalizeForDiff } from './normalize'

type Side = { text: string | null; error: string | null }
const EMPTY: Side = { text: null, error: null }

const label = (r: ObjectRef) => `${r.cluster}/${r.namespace ? `${r.namespace}/` : ''}${r.name}`

/** useNormalized loads an object (Secrets masked: never revealed) for the diff. */
function useNormalized(ref: ObjectRef | null): Side {
  const t = useTransport()
  const key = ref ? JSON.stringify(ref) : null
  const [state, setState] = useState<{ key: string | null } & Side>({ key: null, ...EMPTY })
  useEffect(() => {
    if (!key) return
    let cancelled = false
    const r = JSON.parse(key) as ObjectRef
    t.call('Get', r, { revealSecret: false }).then(
      (o) => {
        if (!cancelled) setState({ key, text: normalizeForDiff(o?.yaml ?? ''), error: null })
      },
      (e: unknown) => {
        if (cancelled) return
        const err = toSparError(e)
        setState({ key, text: null, error: err.code === 'not_found' ? `Not found: ${label(r)}` : err.message })
      },
    )
    return () => {
      cancelled = true
    }
  }, [t, key])
  return state.key === key ? state : EMPTY
}

/** The diff editor on its own, so that its models go when it does. */
function Diff({ original, modified, theme }: { original: string; modified: string; theme: string }) {
  const keepModels = useDiffModelDisposal()
  return (
    <DiffEditor
      original={original}
      modified={modified}
      language="yaml"
      theme={theme}
      keepCurrentOriginalModel
      keepCurrentModifiedModel
      onMount={keepModels}
      options={{ readOnly: true, automaticLayout: true, renderSideBySide: true, minimap: { enabled: false }, fontSize: 12 }}
    />
  )
}

/**
 * ObjectDiff compares one object across clusters (spec §4.10): Compare
 * with… defaults to the same namespace and name on another live cluster,
 * and the right side can be repointed when it is missing there. Both sides
 * are normalised (normalizeForDiff) and shown in a Monaco diff. Secrets are
 * compared masked; nothing here reveals them.
 */
export function ObjectDiff({ left, onOpenChange }: { left: ObjectRef; onOpenChange(open: boolean): void }) {
  const store = useClusterStore()
  const theme = useEditorTheme()
  const live = useStore(store, (s) => s.liveClusters)
  const infos = useStore(store, (s) => s.clusters)
  const others = live.filter((id) => id !== left.cluster).map((id) => ({ id, name: infos.find((c) => c.id === id)?.name ?? id }))
  const [cluster, setCluster] = useState(others[0]?.id ?? '')
  const [namespace, setNamespace] = useState(left.namespace)
  const [name, setName] = useState(left.name)
  const right: ObjectRef | null = cluster && name ? { ...left, cluster, namespace, name } : null
  const a = useNormalized(left)
  const b = useNormalized(right)

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="flex h-[85vh] flex-col sm:max-w-6xl">
        <DialogHeader>
          <DialogTitle>Compare with…</DialogTitle>
          <DialogDescription>Status and server-managed metadata are left out. Secrets are compared masked.</DialogDescription>
        </DialogHeader>
        {others.length === 0 ? (
          <p className="text-xs text-muted-foreground">Make another cluster live (⌘-click it in the catalog) to compare with it.</p>
        ) : (
          <>
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="font-mono" title={label(left)}>
                {label(left)}
              </span>
              <span className="text-muted-foreground">vs</span>
              <select
                aria-label="Cluster"
                className="rounded border bg-background px-1 py-0.5"
                value={cluster}
                onChange={(e) => setCluster(e.target.value)}
              >
                {others.map((c) => (
                  <option key={c.id} value={c.id}>
                    {c.name}
                  </option>
                ))}
              </select>
              {left.namespace && (
                <input
                  aria-label="Namespace"
                  className="w-36 rounded border bg-background px-1 py-0.5"
                  value={namespace}
                  onChange={(e) => setNamespace(e.target.value.trim())}
                />
              )}
              <input
                aria-label="Name"
                className="w-56 rounded border bg-background px-1 py-0.5"
                value={name}
                onChange={(e) => setName(e.target.value.trim())}
              />
            </div>
            {(a.error || b.error) && (
              <p role="alert" className="text-xs text-status-error">
                {a.error ?? b.error}
              </p>
            )}
            <div className="min-h-0 flex-1 rounded border">
              {a.text !== null && b.text !== null && (
                <Diff original={a.text} modified={b.text} theme={theme} />
              )}
            </div>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}
