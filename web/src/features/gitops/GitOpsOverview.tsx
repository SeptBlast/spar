import { useStore } from 'zustand'
import { useClusterStore } from '@/app/spar'
import { list, record, str } from '@/features/details/fields'
import { Overview } from '@/features/details/Overview'
import { Badge, Section, Summary, type Tone } from '@/features/details/overviews/kit'
import type { OverviewProps } from '@/features/details/overviews/registry'
import { isLocalDestination } from './kinds'
import { HealthBadge, ResourceTree, SyncBadge, type ManagedResource } from './ResourceTree'

function managed(object: OverviewProps['object']): ManagedResource[] {
  return list(record(object?.status).resources).map((raw) => {
    const r = record(raw)
    const health = record(r.health)
    return {
      group: str(r.group),
      version: str(r.version),
      kind: str(r.kind),
      namespace: str(r.namespace),
      name: str(r.name),
      sync: str(r.status),
      health: str(health.status),
      message: str(health.message),
      requiresPruning: r.requiresPruning === true,
    }
  })
}

/** An Argo CD Application: its state and the tree of what it manages. */
export function ArgoApplicationOverview(props: OverviewProps) {
  const { paneId, objRef, object } = props
  const server = useStore(useClusterStore(), (s) => s.clusters.find((c) => c.id === objRef.cluster)?.server)
  const spec = record(object?.spec)
  const status = record(object?.status)
  const dest = record(spec.destination)
  const operation = record(status.operationState)
  const resources = managed(object)
  const namespace = str(dest.namespace)
  const local = isLocalDestination({ server: str(dest.server), name: str(dest.name) }, server)
  return (
    <Overview
      {...props}
      summary={
        <div className="grid gap-1.5">
          <Summary>
            <SyncBadge sync={str(record(status.sync).status)} />
            <HealthBadge health={str(record(status.health).status)} />
            {str(operation.phase) && <Badge tone={PHASE_TONE[str(operation.phase)] ?? 'idle'} label={`Operation ${str(operation.phase)}`} />}
          </Summary>
          <p>
            Deploys to {str(dest.name) || str(dest.server) || 'an unnamed cluster'}
            {namespace && `, namespace ${namespace}`}
          </p>
          {str(operation.message) && <p className="break-words text-muted-foreground">{str(operation.message)}</p>}
        </div>
      }
    >
      <Section title="Managed resources">
        {resources.length === 0 ? (
          <p className="text-muted-foreground">No managed resources reported.</p>
        ) : (
          <ResourceTree
            paneId={paneId}
            cluster={objRef.cluster}
            resources={resources}
            local={local}
            namespace={namespace}
          />
        )}
      </Section>
    </Overview>
  )
}

const PHASE_TONE: Record<string, Tone> = {
  Succeeded: 'ok',
  Running: 'info',
  Terminating: 'warn',
  Failed: 'error',
  Error: 'error',
}

/** An ApplicationSet: the Applications it generated, which live beside it. */
export function ArgoApplicationSetOverview(props: OverviewProps) {
  const { paneId, objRef, object } = props
  const resources = managed(object)
  return (
    <Overview {...props}>
      <Section title="Generated applications">
        {resources.length === 0 ? (
          <p className="text-muted-foreground">No applications reported.</p>
        ) : (
          <ResourceTree paneId={paneId} cluster={objRef.cluster} resources={resources} local namespace={objRef.namespace} />
        )}
      </Section>
    </Overview>
  )
}

/** A Flux object: Ready and suspend state above the generic details. */
export function FluxOverview(props: OverviewProps) {
  const conditions = list(record(props.object?.status).conditions).map(record)
  const ready = conditions.find((c) => c.type === 'Ready')
  const stalled = conditions.some((c) => c.type === 'Stalled' && c.status === 'True')
  const suspended = record(props.object?.spec).suspend === true
  const status = str(ready?.status)
  return (
    <Overview
      {...props}
      summary={
        <div className="grid gap-1.5">
          <Summary>
            {status && (
              <Badge
                tone={status === 'True' ? 'ok' : status === 'False' ? 'error' : 'info'}
                label={status === 'True' ? 'Ready' : status === 'False' ? 'Not ready' : 'Reconciling'}
              />
            )}
            {stalled && <Badge tone="error" label="Stalled" />}
            {suspended && <Badge tone="warn" label="Suspended" />}
          </Summary>
          {str(ready?.message) && <p className="break-words">{str(ready?.message)}</p>}
        </div>
      }
    />
  )
}
