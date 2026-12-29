import { useState } from 'react'
import { useEditorTheme } from '@/features/editor/theme'
import { DiffEditor } from '@/lib/monaco'
import { cn } from '@/lib/utils'
import type { HelmObjectChange } from '@/transport/types'

const CHANGE_CLASS: Record<HelmObjectChange['change'], string> = {
  added: 'bg-status-ok/15 text-status-ok',
  changed: 'bg-status-warn/15 text-status-warn',
  removed: 'bg-status-error/15 text-status-error',
  kept: 'bg-muted text-muted-foreground',
}

const keyOf = (c: HelmObjectChange) => `${c.kind}/${c.namespace}/${c.name}`

/** A side-by-side YAML diff. */
export function YamlDiff({ label, original, modified }: { label: string; original: string; modified: string }) {
  const theme = useEditorTheme()
  return (
    <div role="group" aria-label={label} className="h-64 overflow-hidden rounded border">
      <DiffEditor
        original={original}
        modified={modified}
        language="yaml"
        theme={theme}
        // The models are released with the widget; disposing them first throws.
        keepCurrentOriginalModel
        keepCurrentModifiedModel
        options={{ readOnly: true, originalEditable: false, automaticLayout: true, minimap: { enabled: false } }}
      />
    </div>
  )
}

/** The objects that differ between two rendered manifests, one diff at a time. */
export function ObjectChanges({ changes }: { changes: HelmObjectChange[] }) {
  const [picked, setPicked] = useState<string | null>(null)
  if (changes.length === 0) return <p className="text-sm text-muted-foreground">No differences in the rendered objects.</p>
  const shown = changes.find((c) => keyOf(c) === picked) ?? changes[0]
  return (
    <div className="grid gap-2">
      <ul aria-label="Changed objects" className="grid max-h-36 gap-0.5 overflow-y-auto text-xs">
        {changes.map((c) => (
          <li key={keyOf(c)}>
            <button
              type="button"
              aria-pressed={c === shown}
              className={cn('flex w-full items-center gap-2 rounded px-1 py-0.5 text-left', c === shown && 'bg-accent')}
              onClick={() => setPicked(keyOf(c))}
            >
              <span className={cn('rounded px-1.5 font-medium', CHANGE_CLASS[c.change])}>{c.change === 'kept' ? 'kept (resource-policy)' : c.change}</span>
              <span className="truncate font-mono">
                {c.kind} {c.namespace}/{c.name}
              </span>
            </button>
          </li>
        ))}
      </ul>
      <YamlDiff key={keyOf(shown)} label={`Diff of ${shown.kind} ${shown.name}`} original={shown.current} modified={shown.new} />
    </div>
  )
}
