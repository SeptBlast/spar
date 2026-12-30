import { ActionDialog } from './ActionDialog'
import { PortForwardDialog } from '@/features/forwards/PortForwardDialog'
import { ArgoSyncDialog } from '@/features/gitops/ArgoSyncDialog'
import { DebugDialog } from '@/features/shells/DebugDialog'
import { useActionRequest } from './actionStore'
import { DrainDialog } from './DrainDialog'
import { ScaleDialog } from './ScaleDialog'
import { UndoDialog } from './UndoDialog'

/** WorkloadActionHost shows the dialog of the requested action. */
export function WorkloadActionHost() {
  const request = useActionRequest((s) => s.request)
  const close = useActionRequest((s) => s.close)
  if (!request) return null
  const { action, targets, port, seq } = request
  if (action === 'debug') return <DebugDialog key={seq} target={targets[0]} onClose={close} />
  if (action === 'argo-sync') return <ArgoSyncDialog key={seq} target={targets[0]} onClose={close} />
  if (action === 'scale') return <ScaleDialog key={seq} target={targets[0]} onClose={close} />
  if (action === 'undo') return <UndoDialog key={seq} target={targets[0]} onClose={close} />
  if (action === 'drain') return <DrainDialog key={seq} target={targets[0]} onClose={close} />
  if (action === 'forward') return <PortForwardDialog key={seq} target={targets[0]} port={port} onClose={close} />
  return <ActionDialog key={seq} action={action} targets={targets} onClose={close} />
}
