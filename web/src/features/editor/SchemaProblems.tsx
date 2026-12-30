import type { SchemaMarker, YAMLValidation } from '@/transport/types'
import { cn } from '@/lib/utils'

/** The problems of the YAML by line, below the editor; choosing one shows it. */
export function SchemaProblems({ validation, onShow }: { validation: YAMLValidation; onShow(m: SchemaMarker): void }) {
  if (!validation.available) {
    return (
      <p role="status" className="border-t px-2 py-1 text-xs text-muted-foreground">
        Schema check unavailable: {validation.reason}
      </p>
    )
  }
  if (validation.markers.length === 0) return null
  return (
    <ul aria-label="Schema problems" className="max-h-28 shrink-0 overflow-y-auto border-t px-2 py-1 text-xs">
      {validation.markers.map((m, i) => (
        <li key={`${m.line}-${m.column}-${i}`}>
          <button
            type="button"
            className={cn('text-left', m.severity === 'error' ? 'text-status-error' : 'text-status-warn')}
            onClick={() => onShow(m)}
          >
            Line {m.line}: {m.message}
          </button>
        </li>
      ))}
    </ul>
  )
}
