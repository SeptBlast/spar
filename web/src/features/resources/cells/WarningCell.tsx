import { TriangleAlert } from 'lucide-react'
import { sameObject, warningText } from '@/features/warnings/useWarnings'
import { useNow } from '@/lib/age'
import type { ObjectWarning, Row } from '@/transport/types'

/** How long a pod may be not ready before it warns (spec §6.5). */
export const NOT_READY_GRACE_MS = 5 * 60_000

const ERROR_WAITING = new Set(['CrashLoopBackOff', 'ImagePullBackOff', 'ErrImagePull'])

function rough(ms: number): string {
  const m = Math.floor(ms / 60_000)
  if (m < 60) return `${m}m`
  const h = Math.floor(m / 60)
  if (h < 24) return `${h}h`
  return `${Math.floor(h / 24)}d`
}

/**
 * rowWarning is the ⚠ reason of a row at time `now` (ms), or "". Priority:
 * a container waiting in CrashLoopBackOff, ImagePullBackOff or ErrImagePull
 * (the server's warning); Ready=False for more than five minutes, judged
 * live from notReadySince so it appears without a new row event; then the
 * server's other reasons (Evicted, OOMKilled in the last state).
 */
export function rowWarning(row: Row, now: number): string {
  const errorWait = row.containers?.some((c) => c.state === 'waiting' && ERROR_WAITING.has(c.reason))
  if (errorWait && row.warning) return row.warning
  if (row.notReadySince) {
    const since = Date.parse(row.notReadySince)
    if (!Number.isNaN(since) && now - since > NOT_READY_GRACE_MS) return `Not ready for ${rough(now - since)}`
  }
  return row.warning ?? ''
}

/**
 * WarningCell is the ⚠ marker of a row on the shared clock; hovering shows the
 * row's reason and the object's latest Warning event.
 */
export function WarningCell({ row, event }: { row: Row; event?: ObjectWarning }) {
  const now = useNow()
  const events = event && sameObject(event, row.uid, row.mirrorUid) ? warningText(event) : ''
  const warning = [rowWarning(row, now), events].filter(Boolean).join('\n')
  if (!warning) return null
  return (
    <span role="img" aria-label={`Warning: ${warning}`} title={warning} className="flex text-status-warn">
      <TriangleAlert className="size-3.5" aria-hidden />
    </span>
  )
}
