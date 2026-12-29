import { useEffect, useState } from 'react'
import { useDockStore, useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import type { DrainOptions, DrainPlan, DrainPod, ObjectRef } from '@/transport/types'
import { ActionShell } from './ActionShell'
import { errorText } from './actionText'
import { TypedConfirm } from './TypedConfirm'
import { useClusterGuards } from './useClusterGuards'

/** The `kubectl drain` defaults. */
const DEFAULT_TIMEOUT_SECONDS = 300

type Flag = 'ignoreDaemonSets' | 'deleteEmptyDirData' | 'force' | 'disableEviction'

const FLAGS: { key: Flag; label: string }[] = [
  { key: 'ignoreDaemonSets', label: 'Ignore DaemonSet pods' },
  { key: 'deleteEmptyDirData', label: 'Delete emptyDir data' },
  { key: 'force', label: 'Force (pods without a controller)' },
  { key: 'disableEviction', label: 'Disable eviction (delete, bypassing PodDisruptionBudgets)' },
]

function PodList({ title, pods }: { title: string; pods: DrainPod[] }) {
  return (
    <section aria-label={title} className="grid gap-1">
      <h3 className="text-xs font-semibold text-muted-foreground">
        {title} ({pods.length})
      </h3>
      <ul className="grid max-h-40 gap-0.5 overflow-y-auto text-xs">
        {pods.map((p) => (
          <li key={`${p.namespace}/${p.name}`} className="break-all">
            <span className="font-mono">
              {p.namespace}/{p.name}
            </span>
            <span className="text-muted-foreground">
              {[p.owner, p.reason, p.pdb && `PDB ${p.pdb}`].filter(Boolean).map((x) => ` · ${x}`)}
            </span>
          </li>
        ))}
      </ul>
    </section>
  )
}

/**
 * DrainDialog previews a node drain (spec §5.5) and starts it. The preview
 * follows the options that change which pods are affected, and the drain
 * can only be confirmed once it matches them. Production clusters need the
 * node's name typed. Progress is shown in a dock tab.
 */
export function DrainDialog({ target, onClose }: { target: ObjectRef; onClose(): void }) {
  const transport = useTransport()
  const dock = useDockStore()
  const { readOnly, production } = useClusterGuards(target.cluster)
  const [flags, setFlags] = useState<Record<Flag, boolean>>({
    ignoreDaemonSets: true,
    deleteEmptyDirData: false,
    force: false,
    disableEviction: false,
  })
  // Empty keeps each pod's own grace period.
  const [grace, setGrace] = useState('')
  // Empty keeps the default.
  const [timeout, setTimeoutSeconds] = useState(String(DEFAULT_TIMEOUT_SECONDS))
  // Bumped to load the preview again.
  const [refresh, setRefresh] = useState(0)
  const [typed, setTyped] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [preview, setPreview] = useState<{ key: string; plan?: DrainPlan; error?: string | null } | null>(null)

  // A timeout of 0 would silently mean the default, so 1 is the minimum.
  const validNumbers = /^\d*$/.test(grace) && (timeout === '' || /^0*[1-9]\d*$/.test(timeout))
  const options: DrainOptions = {
    ...flags,
    gracePeriodSeconds: grace === '' ? -1 : Number(grace),
    timeoutSeconds: timeout === '' ? DEFAULT_TIMEOUT_SECONDS : Number(timeout),
    confirm: '',
  }
  // Grace period and timeout do not change which pods are affected.
  const flagsKey = JSON.stringify(flags)
  const key = `${refresh}:${flagsKey}`

  useEffect(() => {
    let cancelled = false
    const opts: DrainOptions = {
      ...(JSON.parse(flagsKey) as Record<Flag, boolean>),
      gracePeriodSeconds: -1,
      timeoutSeconds: DEFAULT_TIMEOUT_SECONDS,
      confirm: '',
    }
    transport.call('DrainPreview', target, opts).then(
      (plan) => {
        if (!cancelled) setPreview({ key, plan })
      },
      (e: unknown) => {
        if (!cancelled) setPreview({ key, error: errorText(e) })
      },
    )
    return () => {
      cancelled = true
    }
  }, [transport, target, key, flagsKey])

  const current = preview?.key === key ? preview : null
  const plan = current?.plan
  // A fatal blocker fails the drain; a retryable one (its PDB) is retried
  // until the timeout.
  const stopped = !!plan?.blocked?.some((p) => !p.retryable)

  const run = async () => {
    setBusy(true)
    setError(null)
    try {
      const sessionId = await transport.call('Drain', target, { ...options, confirm: production ? typed : '' })
      dock.getState().openDrain(target, sessionId)
      onClose()
    } catch (e) {
      setBusy(false)
      setError(errorText(e))
      // The pods may have changed since the preview.
      setRefresh((n) => n + 1)
    }
  }

  return (
    <ActionShell
      title={`Drain ${target.name}`}
      description="Cordons the node, then evicts its pods."
      error={error ?? current?.error ?? null}
      busy={busy}
      readOnly={readOnly}
      confirmLabel="Drain"
      confirmDisabled={!plan || stopped || !validNumbers || (production && typed !== target.name)}
      destructive
      onConfirm={() => void run()}
      onClose={onClose}
    >
      <fieldset className="grid gap-1.5 text-sm">
        <legend className="sr-only">Drain options</legend>
        {FLAGS.map((f) => (
          <label key={f.key} className="flex items-center gap-2">
            <input
              type="checkbox"
              className="size-3.5 accent-primary"
              checked={flags[f.key]}
              onChange={(e) => setFlags((v) => ({ ...v, [f.key]: e.target.checked }))}
            />
            {f.label}
          </label>
        ))}
        <div className="grid grid-cols-2 gap-2">
          <label className="grid gap-1">
            <span className="text-xs">Grace period (seconds)</span>
            <Input type="number" min={0} placeholder="Pod default" value={grace} onChange={(e) => setGrace(e.target.value)} />
          </label>
          <label className="grid gap-1">
            <span className="text-xs">Timeout (seconds)</span>
            <Input
              type="number"
              min={1}
              placeholder={String(DEFAULT_TIMEOUT_SECONDS)}
              value={timeout}
              onChange={(e) => setTimeoutSeconds(e.target.value)}
            />
          </label>
        </div>
      </fieldset>
      <Button
        variant="outline"
        size="xs"
        className="justify-self-start"
        disabled={busy || !current}
        onClick={() => {
          setError(null)
          setRefresh((n) => n + 1)
        }}
      >
        Refresh preview
      </Button>
      {!current && (
        <p role="status" className="text-sm text-muted-foreground">
          Loading preview…
        </p>
      )}
      {plan && (
        <>
          {(plan.warnings ?? []).map((w) => (
            <p key={w} className="text-xs text-status-warn">
              {w}
            </p>
          ))}
          {(plan.blocked?.length ?? 0) > 0 && (
            <>
              <PodList title="Blocked" pods={plan.blocked ?? []} />
              <p className="text-xs text-status-warn">
                {stopped
                  ? 'Some pods stop the drain: change the options above.'
                  : 'The drain waits for the PodDisruptionBudgets until the timeout.'}
              </p>
            </>
          )}
          <PodList title="To evict" pods={plan.evict ?? []} />
        </>
      )}
      {production && <TypedConfirm phrase={target.name} value={typed} onChange={setTyped} />}
    </ActionShell>
  )
}
