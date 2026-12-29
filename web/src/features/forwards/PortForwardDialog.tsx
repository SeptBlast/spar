import { useState } from 'react'
import { useDockStore, useTransport } from '@/app/spar'
import { Input } from '@/components/ui/input'
import { ActionShell } from '@/features/actions/ActionShell'
import { errorText, objectLabel } from '@/features/actions/actionText'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { useObjectSubscription } from '@/features/details/useObjectSubscription'
import type { ObjectRef, PortForwardRequest } from '@/transport/types'
import { useSavedRevision } from './forwardStore'
import { podPorts, servicePorts } from './ports'

/**
 * PortForwardDialog starts a port-forward to a Pod or Service: a declared
 * port or any other one, a local port (blank picks a free one) and whether
 * to save it.
 */
export function PortForwardDialog({
  target,
  port: preselected,
  onClose,
}: {
  target: ObjectRef
  port?: string
  onClose(): void
}) {
  const transport = useTransport()
  const dock = useDockStore()
  const { readOnly } = useClusterGuards(target.cluster)
  const { object, error: loadError } = useObjectSubscription(target)
  const service = target.gvr.resource === 'services'
  const choices = object ? (service ? servicePorts(object) : podPorts(object)) : []
  const [edited, setEdited] = useState<string | null>(preselected ?? null)
  const [local, setLocal] = useState('')
  const [save, setSave] = useState(false)
  const [busy, setBusy] = useState(false)
  const [started, setStarted] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const port = (edited ?? choices[0]?.value ?? '').trim()
  const localPort = local === '' ? 0 : /^\d+$/.test(local) ? Number(local) : -1
  const valid = port !== '' && localPort >= 0 && localPort <= 65535

  const run = async () => {
    setBusy(true)
    setError(null)
    const req: PortForwardRequest = {
      cluster: target.cluster,
      namespace: target.namespace,
      kind: service ? 'Service' : 'Pod',
      name: target.name,
      port,
      localPort,
    }
    try {
      await transport.call('StartPortForward', req)
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
      return
    }
    dock.getState().showForwards()
    if (save) {
      try {
        await transport.call('SaveForward', req)
        useSavedRevision.getState().bump()
      } catch (e) {
        setBusy(false)
        setStarted(true)
        setError(`Forwarding started, but it was not saved: ${errorText(e) ?? 'cancelled'}`)
        return
      }
    }
    onClose()
  }

  return (
    <ActionShell
      title={`Port forward ${target.name}`}
      description={`${service ? 'Service' : 'Pod'} ${objectLabel(target)}, on 127.0.0.1 only`}
      error={error ?? loadError?.message ?? null}
      busy={busy}
      readOnly={readOnly}
      confirmLabel="Forward"
      confirmDisabled={!valid || started}
      onConfirm={() => void run()}
      onClose={onClose}
    >
      {choices.length > 0 && (
        <fieldset className="grid gap-1 text-sm">
          <legend className="mb-1">{service ? 'Service ports' : 'Container ports'}</legend>
          {choices.map((c) => (
            <label key={c.label} className="flex items-center gap-2">
              <input type="radio" name="port" checked={port === c.value} onChange={() => setEdited(c.value)} />
              <span className="font-mono text-xs">{c.label}</span>
            </label>
          ))}
        </fieldset>
      )}
      <label className="grid gap-1.5 text-sm">
        <span>Remote port (number or name)</span>
        <Input value={port} onChange={(e) => setEdited(e.target.value)} />
      </label>
      <label className="grid gap-1.5 text-sm">
        <span>Local port</span>
        <Input type="number" min={0} max={65535} placeholder="Auto" value={local} onChange={(e) => setLocal(e.target.value)} />
      </label>
      <label className="flex items-center gap-2 text-sm">
        <input type="checkbox" checked={save} onChange={(e) => setSave(e.target.checked)} />
        Save this forward
      </label>
    </ActionShell>
  )
}
