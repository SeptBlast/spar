import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { Badge, type Tone } from '@/features/details/overviews/kit'
import { useDiscovery } from '@/features/nav/discovery'
import { kindTarget, openObject } from '@/features/resources/links'

/** One managed resource of an Argo CD Application (status.resources). */
export interface ManagedResource {
  group: string
  version: string
  kind: string
  namespace: string
  name: string
  sync: string
  health: string
  message: string
  requiresPruning?: boolean
}

const SYNC_TONE: Record<string, Tone> = { Synced: 'ok', OutOfSync: 'warn' }
const HEALTH_TONE: Record<string, Tone> = {
  Healthy: 'ok',
  Progressing: 'info',
  Degraded: 'error',
  Missing: 'error',
  Suspended: 'warn',
}

export function SyncBadge({ sync }: { sync: string }) {
  return sync ? <Badge tone={SYNC_TONE[sync] ?? 'idle'} label={sync} /> : null
}

export function HealthBadge({ health }: { health: string }) {
  return health ? <Badge tone={HEALTH_TONE[health] ?? 'idle'} label={health} /> : null
}

/**
 * ResourceTree lists managed resources under their kind, with sync and health.
 * A name links to the object when the Application deploys into this cluster
 * (`local`) and the cluster serves the kind. `namespace` is used for a
 * namespaced resource that names none.
 */
export function ResourceTree({
  paneId,
  cluster,
  resources,
  local,
  namespace = '',
}: {
  paneId: string
  cluster: string
  resources: ManagedResource[]
  local: boolean
  namespace?: string
}) {
  const usable = useClusterUsable(cluster)
  const types = useDiscovery(cluster, usable)?.types ?? null
  const kinds = new Map<string, ManagedResource[]>()
  for (const r of resources) {
    const key = r.group ? `${r.kind}.${r.group}` : r.kind
    kinds.set(key, [...(kinds.get(key) ?? []), r])
  }
  return (
    <ul aria-label="Resources" className="grid gap-2">
      {[...kinds.keys()].sort((a, b) => a.localeCompare(b)).map((key) => (
        <li key={key} className="grid gap-1">
          <span className="font-medium text-muted-foreground">{key}</span>
          <ul aria-label={key} className="grid gap-1 border-l pl-3">
            {kinds
              .get(key)!
              .sort((a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name))
              .map((r) => {
                // Only with discovery: a guessed type could open the wrong table.
                const target =
                  local && types ? kindTarget(types, r.group ? `${r.group}/${r.version}` : r.version, r.kind) : null
                const label = r.namespace ? `${r.namespace}/${r.name}` : r.name
                return (
                  <li key={label} className="flex min-w-0 flex-wrap items-center gap-1.5">
                    {target ? (
                      <button
                        type="button"
                        className="truncate font-mono text-primary underline-offset-2 hover:underline"
                        onClick={() => openObject(paneId, cluster, target, r.namespace || namespace, r.name)}
                      >
                        {label}
                      </button>
                    ) : (
                      <span className="truncate font-mono">{label}</span>
                    )}
                    <SyncBadge sync={r.sync} />
                    <HealthBadge health={r.health} />
                    {r.requiresPruning && <Badge tone="warn" label="Requires pruning" />}
                    {r.message && <span className="break-words text-muted-foreground">{r.message}</span>}
                  </li>
                )
              })}
          </ul>
        </li>
      ))}
    </ul>
  )
}
