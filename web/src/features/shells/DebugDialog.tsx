import { useEffect, useId, useState } from 'react'
import { useDockStore, useTransport } from '@/app/spar'
import { ActionShell } from '@/features/actions/ActionShell'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { useObjectSubscription } from '@/features/details/useObjectSubscription'
import { podTarget } from '@/features/dock/podTarget'
import type { ObjectRef } from '@/transport/types'
import { parseCommand } from './parseCommand'

const FIELD = 'w-full rounded border bg-background px-2 py-1 font-mono text-xs'

/**
 * DebugDialog picks the target container, image and command of a pod's debug
 * (ephemeral) container, then opens its terminal in the dock.
 */
export function DebugDialog({ target, onClose }: { target: ObjectRef; onClose(): void }) {
  const t = useTransport()
  const dock = useDockStore()
  const { readOnly } = useClusterGuards(target.cluster)
  const { object } = useObjectSubscription(target)
  const containers = podTarget(target, object).containers.filter((c) => c.kind !== 'init')
  // null: not chosen yet, so the first main container.
  const [container, setContainer] = useState<string | null>(null)
  const chosen = container ?? containers.find((c) => c.kind === 'main')?.name ?? ''
  const [image, setImage] = useState('')
  const [command, setCommand] = useState('')
  const [fallback, setFallback] = useState('busybox')
  const ids = useId()

  useEffect(() => {
    // The placeholder only: an empty image is the configured one anyway.
    t.call('GetSettings').then(
      (s) => setFallback(s.debugImage || 'busybox'),
      () => {},
    )
  }, [t])

  const argv = parseCommand(command)

  const start = () => {
    if (!argv) return
    void dock.getState().openDebug(target, {
      target: chosen,
      image: image.trim(),
      command: argv,
    })
    onClose()
  }

  return (
    <ActionShell
      title={`Debug ${target.name}`}
      description="Adds an ephemeral container to the pod and opens a terminal in it."
      error={argv ? null : 'Close the quote, or remove the backslash at the end of the command.'}
      busy={false}
      readOnly={readOnly}
      confirmLabel="Start debug container"
      confirmDisabled={!argv}
      onConfirm={start}
      onClose={onClose}
    >
      <div className="grid gap-2 text-xs">
        <label className="grid gap-1" htmlFor={`${ids}-target`}>
          <span className="font-medium">Share the processes of</span>
          <select id={`${ids}-target`} className={FIELD} value={chosen} onChange={(e) => setContainer(e.target.value)}>
            <option value="">No container</option>
            {containers.map((c) => (
              <option key={c.name} value={c.name}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
        <label className="grid gap-1" htmlFor={`${ids}-image`}>
          <span className="font-medium">Image</span>
          <input id={`${ids}-image`} className={FIELD} placeholder={fallback} value={image} onChange={(e) => setImage(e.target.value)} />
        </label>
        <label className="grid gap-1" htmlFor={`${ids}-command`}>
          <span className="font-medium">Command (optional)</span>
          <input
            id={`${ids}-command`}
            className={FIELD}
            placeholder="The image's own"
            value={command}
            onChange={(e) => setCommand(e.target.value)}
          />
        </label>
        <p className="text-muted-foreground">
          Ephemeral containers cannot be removed: this one stays in the pod spec until the pod is deleted.
        </p>
      </div>
    </ActionShell>
  )
}
