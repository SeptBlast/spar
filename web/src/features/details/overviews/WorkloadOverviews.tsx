import { CalendarClock, Pause, RotateCw } from 'lucide-react'
import { formatAge, useNow } from '@/lib/age'
import { Overview } from '../Overview'
import { list, record, str, type Obj } from '../fields'
import { Collapsible } from './Collapsible'
import { Badge, PodTemplate, ReplicaBar, Section, SelectedPods, Stat, Summary, type Tone } from './kit'
import { n, selectorString } from './kitFormat'
import { count } from './podFormat'
import { Chip, Prop, PropertiesTable } from './PropertiesTable'
import type { OverviewProps } from './registry'

const JOBS_GVR = { group: 'batch', version: 'v1', resource: 'jobs' }

const ago = (ts: unknown, now: number) => {
  const s = str(ts)
  return s ? `${formatAge(new Date(s), new Date(now))} ago` : ''
}

function condition(object: Obj, type: string): Obj | undefined {
  return list(record(object.status).conditions).find((c) => str(c.type) === type)
}

/** The kind label of a workload resource, for text. */
const KIND: Record<string, string> = {
  deployments: 'Deployment',
  statefulsets: 'StatefulSet',
  daemonsets: 'DaemonSet',
  replicasets: 'ReplicaSet',
}

/**
 * rolloutBadge summarises a workload's rollout from its counts and the
 * Progressing condition (Deployments): complete, in progress, stalled
 * (ProgressDeadlineExceeded) or paused.
 */
function rolloutBadge(object: Obj, desired: number, ready: number, updated: number) {
  const spec = record(object.spec)
  if (spec.paused === true) return <Badge tone="idle" icon={Pause} label="Paused" title="Rollout paused (spec.paused)" />
  const progressing = condition(object, 'Progressing')
  if (str(progressing?.reason) === 'ProgressDeadlineExceeded')
    return <Badge tone="error" label="Rollout stalled" title={str(progressing?.message) || 'Progress deadline exceeded'} />
  if (updated < desired || ready < desired)
    return <Badge tone="warn" icon={RotateCw} label="Rolling out" title={`${updated} of ${desired} up to date, ${ready} ready`} />
  return <Badge tone="ok" label="Up to date" title="Every replica runs the current template and is ready" />
}

/**
 * WorkloadOverview covers Deployments, StatefulSets, DaemonSets and
 * ReplicaSets (spec §6.6): replicas against desired, rollout state and
 * strategy, the selector, the live pods it selects and the pod template.
 */
export function WorkloadOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const status = record(object.status)
  const meta = record(object.metadata)
  const resource = objRef.gvr.resource
  const daemon = resource === 'daemonsets'

  const desired = daemon ? n(status.desiredNumberScheduled) : typeof spec.replicas === 'number' ? spec.replicas : 1
  const ready = daemon ? n(status.numberReady) : n(status.readyReplicas)
  const updated = daemon ? n(status.updatedNumberScheduled) : resource === 'replicasets' ? ready : n(status.updatedReplicas)
  const available = daemon ? n(status.numberAvailable) : n(status.availableReplicas)
  const strategy = record(spec.strategy ?? spec.updateStrategy)
  const rolling = record(strategy.rollingUpdate)
  const selector = selectorString(spec.selector)
  const revision = str(record(meta.annotations)['deployment.kubernetes.io/revision'])
  const claims = list(spec.volumeClaimTemplates)

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <ReplicaBar desired={desired} ready={ready} updated={updated} available={available} label={daemon ? 'nodes ready' : 'ready'} />
          {resource !== 'replicasets' && rolloutBadge(object, desired, ready, updated)}
          {daemon && n(status.numberMisscheduled) > 0 && (
            <Badge tone="warn" label={`${n(status.numberMisscheduled)} misscheduled`} title="Pods running on nodes they should not run on" />
          )}
          {!daemon && n(status.unavailableReplicas) > 0 && (
            <Badge tone="warn" label={`${n(status.unavailableReplicas)} unavailable`} title="status.unavailableReplicas" />
          )}
        </Summary>
      }
    >
      <Section title={`${KIND[resource] ?? 'Workload'} Properties`}>
        <PropertiesTable>
          <Prop label={daemon ? 'Desired nodes' : 'Replicas'}>{String(desired)}</Prop>
          <Prop label="Up to date">{String(updated)}</Prop>
          <Prop label="Available">{String(available)}</Prop>
          <Prop label="Strategy">
            {str(strategy.type)}
            {str(strategy.type) === 'RollingUpdate' &&
              (rolling.maxSurge !== undefined || rolling.maxUnavailable !== undefined) &&
              ` (max surge ${str(rolling.maxSurge ?? '25%')}, max unavailable ${str(rolling.maxUnavailable ?? '25%')})`}
            {rolling.partition !== undefined && ` (partition ${str(rolling.partition)})`}
          </Prop>
          <Prop label="Revision">{revision || str(status.currentRevision)}</Prop>
          {str(status.updateRevision) && str(status.updateRevision) !== str(status.currentRevision) && (
            <Prop label="Updating to">{str(status.updateRevision)}</Prop>
          )}
          <Prop label="Service">{str(spec.serviceName)}</Prop>
          <Prop label="Pod management">{str(spec.podManagementPolicy)}</Prop>
          <Prop label="Min ready">{spec.minReadySeconds ? `${str(spec.minReadySeconds)}s` : ''}</Prop>
          <Prop label="Progress deadline">{spec.progressDeadlineSeconds ? `${str(spec.progressDeadlineSeconds)}s` : ''}</Prop>
          <Prop label="History limit">{spec.revisionHistoryLimit !== undefined ? str(spec.revisionHistoryLimit) : ''}</Prop>
          <Prop label="Selector">
            {selector ? (
              <ul className="flex flex-wrap gap-1">
                {selector.split(',').map((s) => (
                  <Chip key={s}>{s}</Chip>
                ))}
              </ul>
            ) : null}
          </Prop>
        </PropertiesTable>
      </Section>

      {claims.length > 0 && (
        <Section title="Volume Claim Templates">
          <ul className="grid gap-1">
            {claims.map((c) => {
              const cs = record(c.spec)
              const storage = str(record(record(cs.resources).requests).storage)
              const modes = Array.isArray(cs.accessModes) ? cs.accessModes.map(str).join(', ') : ''
              return (
                <li key={str(record(c.metadata).name)} className="flex flex-wrap gap-x-3">
                  <span className="font-mono">{str(record(c.metadata).name)}</span>
                  {storage && <span>{storage}</span>}
                  {str(cs.storageClassName) && <span className="text-muted-foreground">class {str(cs.storageClassName)}</span>}
                  {modes && <span className="text-muted-foreground">{modes}</span>}
                </li>
              )
            })}
          </ul>
        </Section>
      )}

      <Section title="Pods">
        <SelectedPods cluster={objRef.cluster} namespace={objRef.namespace} selector={selector} onSelect={onSelect} />
      </Section>

      <Section title="Pod Template">
        <PodTemplate template={spec.template} />
      </Section>
    </Overview>
  )
}

/** jobState grades a Job from its conditions and counts. */
function jobState(object: Obj): { tone: Tone; label: string; title: string } {
  const status = record(object.status)
  const failed = condition(object, 'Failed')
  if (str(failed?.status) === 'True') return { tone: 'error', label: 'Failed', title: str(failed?.message) || str(failed?.reason) || 'Job failed' }
  if (str(condition(object, 'Complete')?.status) === 'True') return { tone: 'ok', label: 'Complete', title: 'All completions succeeded' }
  if (record(object.spec).suspend === true) return { tone: 'idle', label: 'Suspended', title: 'spec.suspend is true' }
  if (n(status.active) > 0) return { tone: 'info', label: 'Running', title: `${n(status.active)} active pod(s)` }
  return { tone: 'idle', label: 'Pending', title: 'No pod started yet' }
}

/**
 * JobOverview: completion state, succeeded/failed/active counts against
 * completions, timing and limits, the Job's pods and its pod template.
 */
export function JobOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  const now = useNow()
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const status = record(object.status)
  const st = jobState(object)
  const completions = typeof spec.completions === 'number' ? spec.completions : 1
  const start = str(status.startTime)
  const end = str(status.completionTime)
  const duration = start ? formatAge(new Date(start), end ? new Date(end) : new Date(now)) : ''

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone={st.tone} label={st.label} title={st.title} />
          <ReplicaBar desired={completions} ready={n(status.succeeded)} label="succeeded" />
          <Stat label="Active" value={n(status.active)} title="Pods running now" />
          <Stat label="Failed" value={n(status.failed)} tone={n(status.failed) > 0 ? 'error' : undefined} title="Failed pod attempts" />
        </Summary>
      }
    >
      <Section title="Job Properties">
        <PropertiesTable>
          <Prop label="Completions">{String(completions)}</Prop>
          <Prop label="Parallelism">{spec.parallelism !== undefined ? str(spec.parallelism) : ''}</Prop>
          <Prop label="Completion mode">{str(spec.completionMode)}</Prop>
          <Prop label="Started">{ago(start, now)}</Prop>
          <Prop label="Finished">{ago(end, now)}</Prop>
          <Prop label={end ? 'Duration' : 'Running for'}>{duration}</Prop>
          <Prop label="Backoff limit">{spec.backoffLimit !== undefined ? str(spec.backoffLimit) : ''}</Prop>
          <Prop label="Deadline">{spec.activeDeadlineSeconds ? `${str(spec.activeDeadlineSeconds)}s` : ''}</Prop>
          <Prop label="Clean up after">{spec.ttlSecondsAfterFinished !== undefined ? `${str(spec.ttlSecondsAfterFinished)}s` : ''}</Prop>
        </PropertiesTable>
      </Section>
      <Section title="Pods">
        <SelectedPods cluster={objRef.cluster} namespace={objRef.namespace} selector={selectorString(spec.selector)} onSelect={onSelect} />
      </Section>
      <Section title="Pod Template">
        <PodTemplate template={spec.template} />
      </Section>
    </Overview>
  )
}

/**
 * CronJobOverview: schedule (with time zone), suspended state, concurrency,
 * last schedule and success, the active Jobs as links and the job's pod
 * template.
 */
export function CronJobOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  const now = useNow()
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const status = record(object.status)
  const active = list(status.active)
  const suspended = spec.suspend === true
  const jobSpec = record(record(spec.jobTemplate).spec)

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge
            tone={suspended ? 'idle' : 'info'}
            icon={suspended ? Pause : CalendarClock}
            label={suspended ? 'Suspended' : str(spec.schedule)}
            title={suspended ? 'spec.suspend is true: no new Jobs start' : `Schedule${str(spec.timeZone) ? ` (${str(spec.timeZone)})` : ''}`}
          />
          <Stat label="Active jobs" value={active.length} />
          {str(status.lastScheduleTime) && <Stat label="Last run" value={ago(status.lastScheduleTime, now)} title={str(status.lastScheduleTime)} />}
          {str(status.lastSuccessfulTime) && (
            <Stat label="Last success" value={ago(status.lastSuccessfulTime, now)} tone="ok" title={str(status.lastSuccessfulTime)} />
          )}
        </Summary>
      }
    >
      <Section title="CronJob Properties">
        <PropertiesTable>
          <Prop label="Schedule">
            <span className="font-mono">{str(spec.schedule)}</span>
          </Prop>
          <Prop label="Time zone">{str(spec.timeZone)}</Prop>
          <Prop label="Concurrency">{str(spec.concurrencyPolicy) || 'Allow'}</Prop>
          <Prop label="Starting deadline">{spec.startingDeadlineSeconds ? `${str(spec.startingDeadlineSeconds)}s` : ''}</Prop>
          <Prop label="Keep successful">{spec.successfulJobsHistoryLimit !== undefined ? str(spec.successfulJobsHistoryLimit) : ''}</Prop>
          <Prop label="Keep failed">{spec.failedJobsHistoryLimit !== undefined ? str(spec.failedJobsHistoryLimit) : ''}</Prop>
          <Prop label="Job backoff limit">{jobSpec.backoffLimit !== undefined ? str(jobSpec.backoffLimit) : ''}</Prop>
        </PropertiesTable>
      </Section>
      {active.length > 0 && (
        <Section title="Active Jobs">
          <ul className="grid gap-0.5">
            {active.map((j) => (
              <li key={str(j.uid) || str(j.name)}>
                <button
                  type="button"
                  className="font-mono text-primary underline-offset-2 hover:underline"
                  onClick={() => onSelect({ cluster: objRef.cluster, gvr: JOBS_GVR, namespace: str(j.namespace) || objRef.namespace, name: str(j.name) })}
                >
                  {str(j.name)}
                </button>
              </li>
            ))}
          </ul>
        </Section>
      )}
      <Section title="Job Pod Template">
        <Collapsible label={count(list(record(record(jobSpec.template).spec).containers).length, 'container')} defaultOpen>
          <PodTemplate template={jobSpec.template} />
        </Collapsible>
      </Section>
    </Overview>
  )
}

