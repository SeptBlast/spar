import { ExternalLink, Square } from 'lucide-react'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import { openLocal } from './ForwardDialog'
import { usePortForwards } from './portForwardStore'

/**
 * ForwardsPanel lists the running port forwards (a dock tab): local
 * address, target and state, with Open and Stop.
 */
export function ForwardsPanel() {
  const t = useTransport()
  const forwards = usePortForwards((s) => s.forwards)
  const stop = usePortForwards((s) => s.stop)
  if (forwards.length === 0) {
    return <p className="p-3 text-xs text-muted-foreground">No port forwards. Use Forward on a pod or Service port.</p>
  }
  return (
    <ul aria-label="Port forwards" className="grid content-start gap-1 overflow-auto p-2 text-xs">
      {forwards.map((f) => (
        <li key={f.id} className="flex items-center gap-3 rounded border px-2 py-1">
          <span
            className={cn('size-2 shrink-0 rounded-full', f.state === 'active' ? 'bg-status-ok' : 'bg-status-warn')}
            role="img"
            aria-label={f.state}
            title={f.message || f.state}
          />
          <span className="font-mono">127.0.0.1:{f.localPort}</span>
          <span className="text-muted-foreground">→</span>
          <span className="truncate font-mono" title={`${f.cluster} · pod ${f.pod}`}>
            {f.kind === 'service' ? 'svc' : 'pod'}/{f.namespace}/{f.name}:{f.port}
          </span>
          {f.state === 'reconnecting' && <span className="truncate text-status-warn">Reconnecting: {f.message}</span>}
          <span className="ml-auto flex gap-1">
            <Button size="icon-xs" variant="ghost" aria-label={`Open 127.0.0.1:${f.localPort}`} title="Open in browser" onClick={() => openLocal(f.localPort)}>
              <ExternalLink aria-hidden />
            </Button>
            <Button size="icon-xs" variant="ghost" aria-label={`Stop forward ${f.localPort}`} title="Stop" onClick={() => void stop(t, f.id)}>
              <Square aria-hidden />
            </Button>
          </span>
        </li>
      ))}
    </ul>
  )
}
