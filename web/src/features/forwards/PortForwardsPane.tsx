import { Copy, ExternalLink, Play, Save, Square, Trash2 } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useStore } from 'zustand'
import { useClusterStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { errorText } from '@/features/actions/actionText'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { isUsable } from '@/features/clusters/clusterStore'
import { shortName } from '@/features/clusters/health'
import { writeClipboard } from '@/lib/clipboard'
import { cn } from '@/lib/utils'
import type { PortForward, PortForwardState, PortForwardTarget, SavedForward } from '@/transport/types'
import { useSavedRevision } from './forwardStore'
import { usePortForwards } from './usePortForwards'

const STATE_CLASS: Record<PortForwardState, string> = {
  starting: 'text-muted-foreground',
  active: 'text-status-ok',
  reconnecting: 'text-status-warn',
  error: 'text-status-error',
  stopped: 'text-muted-foreground',
}

const targetLabel = (t: PortForwardTarget) => `${t.namespace}/${t.kind.toLowerCase()}/${t.name}:${t.port}`

const isSaved = (f: PortForward, s: SavedForward) =>
  s.id === f.savedId ||
  (s.cluster === f.cluster &&
    s.namespace === f.namespace &&
    s.kind === f.kind &&
    s.name === f.name &&
    s.port === f.port &&
    s.localPort === f.localPort)

/**
 * PortForwardsPane lists the running and saved port-forwards (spec §5.5).
 * A saved forward starts only from its Start button.
 */
export function PortForwardsPane() {
  const transport = useTransport()
  const clusterState = useStore(useClusterStore())
  const { forwards, saved, error: loadError } = usePortForwards()
  const [actionError, setActionError] = useState<string | null>(null)
  const [note, setNote] = useState<string | null>(null)

  const clusterName = (id: string) => shortName(clusterState.clusters.find((c) => c.id === id)?.name ?? id)

  const run = async (call: () => Promise<unknown>) => {
    setActionError(null)
    setNote(null)
    try {
      await call()
    } catch (e) {
      setActionError(errorText(e))
    }
  }
  const savedChanged = () => useSavedRevision.getState().bump()

  /** Why a saved forward cannot be started now. */
  const startRefusal = (s: SavedForward): string | undefined => {
    const info = clusterState.clusters.find((c) => c.id === s.cluster)
    if (!info) return `Context ${s.context} of ${s.file} is not loaded`
    if (info.tags.readOnly) return READ_ONLY_TOOLTIP
    if (!isUsable(clusterState, s.cluster)) return 'Connect the cluster first'
    if (forwards.some((f) => f.savedId === s.id && f.state !== 'error')) return 'Already running'
    return undefined
  }

  const error = actionError ?? loadError
  return (
    <div className="min-h-0 flex-1 overflow-auto p-2 text-xs">
      {error && (
        <p role="alert" className="mb-2 break-words text-status-error">
          {error}
        </p>
      )}
      {note && (
        <p role="status" className="mb-2 text-muted-foreground">
          {note}
        </p>
      )}
      <section aria-label="Active port forwards">
        <h2 className="mb-1 font-medium">Active</h2>
        {forwards.length === 0 ? (
          <p className="text-muted-foreground">No port forwards. Use “Port forward” on a Pod or Service.</p>
        ) : (
          <ul className="grid gap-1">
            {forwards.map((f) => (
              <Row key={f.id}>
                <span className="font-mono">{f.address}</span>
                <span className="truncate" title={`${f.cluster} · ${targetLabel(f)}`}>
                  → {clusterName(f.cluster)} · {targetLabel(f)}
                  {f.pod && <span className="text-muted-foreground"> (pod {f.pod}:{f.podPort})</span>}
                </span>
                <span className={cn('truncate', STATE_CLASS[f.state])} title={f.reason}>
                  {f.state}
                  {f.reason && `: ${f.reason}`}
                </span>
                <span className="ml-auto flex shrink-0 gap-0.5">
                  <IconButton
                    label={`Copy address ${f.address}`}
                    onClick={() =>
                      void run(async () => {
                        await writeClipboard(f.address)
                        setNote(`Copied ${f.address}`)
                      })
                    }
                  >
                    <Copy />
                  </IconButton>
                  <IconButton
                    label={`Open ${f.address} in browser`}
                    disabled={f.state === 'error'}
                    // Only ever the loopback address the forward listens on.
                    onClick={() => transport.openURL(`http://127.0.0.1:${f.localPort}`)}
                  >
                    <ExternalLink />
                  </IconButton>
                  {!saved.some((s) => isSaved(f, s)) && (
                    <IconButton
                      label={`Save ${targetLabel(f)}`}
                      reason={clusterState.clusters.find((c) => c.id === f.cluster)?.tags.readOnly ? READ_ONLY_TOOLTIP : undefined}
                      onClick={() =>
                        void run(async () => {
                          const { cluster, namespace, kind, name, port, localPort } = f
                          await transport.call('SaveForward', { cluster, namespace, kind, name, port, localPort })
                          savedChanged()
                        })
                      }
                    >
                      <Save />
                    </IconButton>
                  )}
                  <IconButton
                    label={`Stop ${targetLabel(f)}`}
                    onClick={() => void run(() => transport.call('StopPortForward', f.id))}
                  >
                    <Square />
                  </IconButton>
                </span>
              </Row>
            ))}
          </ul>
        )}
      </section>
      <section aria-label="Saved port forwards" className="mt-3">
        <h2 className="mb-1 font-medium">Saved</h2>
        {saved.length === 0 ? (
          <p className="text-muted-foreground">Nothing saved. Saved forwards start only when you click Start.</p>
        ) : (
          <ul className="grid gap-1">
            {saved.map((s) => (
              <Row key={s.id}>
                <span className="font-mono">{s.localPort ? `127.0.0.1:${s.localPort}` : 'auto'}</span>
                <span className="truncate" title={`${s.file} · ${s.context}`}>
                  → {s.cluster ? clusterName(s.cluster) : shortName(s.context)} · {targetLabel(s)}
                </span>
                <span className="ml-auto flex shrink-0 gap-0.5">
                  <IconButton
                    label={`Start ${targetLabel(s)}`}
                    reason={startRefusal(s)}
                    onClick={() => void run(() => transport.call('StartSavedForward', s.id))}
                  >
                    <Play />
                  </IconButton>
                  <IconButton
                    label={`Delete saved ${targetLabel(s)}`}
                    onClick={() =>
                      void run(async () => {
                        await transport.call('DeleteSavedForward', s.id)
                        savedChanged()
                      })
                    }
                  >
                    <Trash2 />
                  </IconButton>
                </span>
              </Row>
            ))}
          </ul>
        )}
      </section>
    </div>
  )
}

function Row({ children }: { children: ReactNode }) {
  return <li className="flex min-w-0 items-center gap-2 border-b pb-1">{children}</li>
}

/** A disabled button gets no pointer events, so the reason sits on a wrapper. */
function IconButton({
  label,
  reason,
  disabled,
  onClick,
  children,
}: {
  label: string
  /** Why the button cannot be used. */
  reason?: string
  disabled?: boolean
  onClick(): void
  children: ReactNode
}) {
  return (
    <span className="inline-flex" title={reason ?? label}>
      <Button variant="ghost" size="icon-xs" aria-label={label} disabled={disabled || !!reason} onClick={onClick}>
        {children}
      </Button>
    </span>
  )
}
