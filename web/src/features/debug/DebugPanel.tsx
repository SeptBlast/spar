import { X } from 'lucide-react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { usePolledCall } from '@/features/resources/usePolledCall'

const POLL_MS = 2000

/**
 * DebugPanel (⌘⇧D, spec §6.7) polls Debug() every 2 s while shown: active
 * informers, subscriptions and sessions in the backend. Debug() reads
 * process state only and never contacts a cluster. Closing views should
 * show informers dropping after their 60 s idle grace.
 */
export function DebugPanel({ onClose }: { onClose(): void }) {
  const t = useTransport()
  const { data, error } = usePolledCall('debug', () => t.call('Debug'), POLL_MS)
  const rows: [string, number | undefined][] = [
    ['Active informers', data?.activeInformers],
    ['Subscriptions', data?.subscriptions],
    ['Sessions', data?.sessions],
  ]
  return (
    <aside
      aria-label="Debug"
      className="fixed right-3 bottom-3 z-40 w-56 rounded-md border bg-popover p-2 text-xs text-popover-foreground shadow-lg"
    >
      <div className="mb-1 flex items-center font-semibold">
        Debug
        <Button variant="ghost" size="icon-xs" className="ml-auto" aria-label="Close debug panel" onClick={onClose}>
          <X />
        </Button>
      </div>
      <dl className="grid grid-cols-[1fr_auto] gap-x-2 gap-y-0.5">
        {rows.map(([label, v]) => (
          <div key={label} className="contents">
            <dt className="text-muted-foreground">{label}</dt>
            <dd className="text-right font-mono tabular-nums">{v ?? '…'}</dd>
          </div>
        ))}
      </dl>
      <p className="mt-1 text-muted-foreground">
        Version <span className="font-mono">{data?.version ?? '…'}</span>
      </p>
      {error && (
        <p role="alert" className="mt-1 text-status-error">
          {error.message}
        </p>
      )}
    </aside>
  )
}
