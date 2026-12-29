import { useState } from 'react'
import { useDockStore, useTransport } from '@/app/spar'
import { ActionShell } from '@/features/actions/ActionShell'
import { errorText } from '@/features/actions/actionText'
import { TypedConfirm } from '@/features/actions/TypedConfirm'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { ChangeDialog } from './ChangeDialog'
import { useHelm, type ReleaseKey } from './helmStore'

/** HelmActionHost shows the requested Helm dialog. */
export default function HelmActionHost() {
  const request = useHelm((s) => s.request)
  const close = useHelm((s) => s.close)
  if (!request) return null
  const { seq } = request
  switch (request.kind) {
    case 'upgrade':
      return <ChangeDialog key={seq} start={{ mode: 'upgrade', release: request.release }} onClose={close} />
    case 'install':
      return <ChangeDialog key={seq} start={{ ...request, mode: 'install' }} onClose={close} />
    case 'rollback':
      return <ConfirmDialog key={seq} release={request.release} revision={request.revision} onClose={close} />
    case 'uninstall':
      return <ConfirmDialog key={seq} release={request.release} onClose={close} />
  }
}

/**
 * ConfirmDialog rolls a release back to `revision`, or uninstalls it when no
 * revision is given. Production clusters need the release's name typed.
 */
function ConfirmDialog({ release, revision, onClose }: { release: ReleaseKey; revision?: number; onClose(): void }) {
  const transport = useTransport()
  const dock = useDockStore()
  const { readOnly, production } = useClusterGuards(release.cluster)
  const rollback = revision !== undefined
  const [keepHistory, setKeepHistory] = useState(false)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const run = async () => {
    setBusy(true)
    setError(null)
    const { cluster, namespace, name } = release
    const confirm = production ? typed : ''
    try {
      const id = rollback
        ? await transport.call('HelmRollback', cluster, namespace, name, revision, { confirm })
        : await transport.call('HelmUninstall', cluster, namespace, name, { keepHistory, confirm })
      dock.getState().openHelm(release, id, `${rollback ? 'rollback' : 'uninstall'} ${name}`)
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
    }
  }

  return (
    <ActionShell
      title={rollback ? `Roll back ${release.name} to revision ${revision}` : `Uninstall ${release.name}`}
      description={`${release.namespace}/${release.name}`}
      error={error}
      busy={busy}
      readOnly={readOnly}
      confirmLabel={rollback ? 'Roll back' : 'Uninstall'}
      confirmDisabled={production && typed !== release.name}
      destructive
      onConfirm={() => void run()}
      onClose={onClose}
    >
      {!rollback && (
        <label className="flex items-center gap-2 text-sm">
          <input
            type="checkbox"
            className="size-3.5 accent-primary"
            checked={keepHistory}
            onChange={(e) => setKeepHistory(e.target.checked)}
          />
          Keep the release history
        </label>
      )}
      {production && <TypedConfirm phrase={release.name} value={typed} onChange={setTyped} />}
    </ActionShell>
  )
}
