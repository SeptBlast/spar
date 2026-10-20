import { TriangleAlert } from 'lucide-react'

/** WarningCell is the ⚠ marker of a row; hovering shows the reason. */
export function WarningCell({ warning }: { warning: string | undefined }) {
  if (!warning) return null
  return (
    <span role="img" aria-label={`Warning: ${warning}`} title={warning} className="flex text-status-warn">
      <TriangleAlert className="size-3.5" aria-hidden />
    </span>
  )
}
