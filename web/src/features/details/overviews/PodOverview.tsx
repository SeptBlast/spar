import { TriangleAlert } from 'lucide-react'
import type { ReactNode } from 'react'
import { useDockStore } from '@/app/spar'
import { useActionRequest } from '@/features/actions/actionStore'
import { useClusterGuards } from '@/features/actions/useClusterGuards'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { podTarget } from '@/features/dock/podTarget'
import { useDiscovery } from '@/features/nav/discovery'
import { LinkCell } from '@/features/resources/cells/LinkCell'
import { kindTarget, openNamespace, openObject } from '@/features/resources/links'
import { ContainerCharts, PodCharts } from '@/features/metrics/MetricsCharts'
import { PodSeriesProvider } from '@/features/metrics/PodSeries'
import { PodGpus } from '@/features/gpu/GpuPanel'
import { asksForNvidiaGpu } from '@/features/gpu/nvidia'
import { useContainerMetrics, useNamespaceMetrics, type Metrics } from '@/features/resources/usePodMetrics'
import { sameObject, useWarnings, warningText } from '@/features/warnings/useWarnings'
import { useNow } from '@/lib/age'
import { formatTimestamp } from '@/lib/time'
import { cn } from '@/lib/utils'
import { EventList } from '../EventsTab'
import { list, record, str, stringMap, visibleAnnotations } from '../fields'
import { useObjectEvents } from '../useObjectEvents'
import { Collapsible } from './Collapsible'
import { ContainerSection } from './ContainerSection'
import { PodResourcesSection } from './PodResourcesSection'
import { Chip, KeyValueChips, Prop, PropertiesTable } from './PropertiesTable'
import { count, nodeAffinityRules, toleration } from './podFormat'
import type { OverviewProps } from './registry'
import { VolumesSection, type OpenRef } from './VolumesSection'

const PHASE_CLASS: Record<string, string> = {
  Running: 'text-status-ok',
  Succeeded: 'text-muted-foreground',
  Pending: 'text-status-warn',
  Failed: 'text-status-error',
  Unknown: 'text-status-warn',
}

function Section({ title, children, className }: { title: string; children: ReactNode; className?: string }) {
  return (
    <section aria-label={title} className={cn('grid gap-2', className)}>
      <h3 className="font-semibold tracking-wide text-muted-foreground uppercase">{title}</h3>
      {children}
    </section>
  )
}

interface PodWarningProps {
  cluster: string
  namespace: string
  name: string
  uid: string
  mirrorUid?: string
}

/** The ⚠ of a pod with recent Warning events; hovering shows the latest. */
function PodWarning({ cluster, namespace, name, uid, mirrorUid }: PodWarningProps) {
  const { data } = useWarnings(cluster, [namespace])
  const w = data?.objects.find(
    (o) => o.apiVersion === 'v1' && o.kind === 'Pod' && o.namespace === namespace && o.name === name && sameObject(o, uid, mirrorUid),
  )
  if (!w) return null
  return (
    <p role="status" title={warningText(w)} className="flex items-center gap-1.5 text-status-warn">
      <TriangleAlert className="size-3.5 shrink-0" aria-hidden />
      <span className="truncate">{warningText(w)}</span>
    </p>
  )
}

function MetricsSlot({
  cluster,
  namespace,
  name,
  metrics: { usage, error },
  gpu,
  running,
}: {
  cluster: string
  namespace: string
  name: string
  metrics: Metrics
  /** The pod asks for an NVIDIA GPU. */
  gpu: boolean
  running: boolean
}) {
  const pod = `${namespace}/${name}`
  const usable = useClusterUsable(cluster)
  const mine = usage?.[pod]
  let body: ReactNode
  if (!usable) body = <p className="text-muted-foreground">Not connected: usage shows once the cluster is connected.</p>
  else if (error) body = <p className="text-status-warn">Usage unavailable: {error.message}</p>
  else if (!usage) body = <p className="text-muted-foreground">Loading usage…</p>
  else if (!mine) body = <p className="text-muted-foreground">No usage reported by metrics-server for this pod.</p>
  else
    body = (
      <PropertiesTable>
        <Prop label="CPU">{mine.cpu}</Prop>
        <Prop label="Memory">{mine.memory}</Prop>
      </PropertiesTable>
    )
  return (
    <section aria-label="Metrics" className="grid gap-1.5 rounded border border-dashed p-2">
      {body}
      <p className="text-[11px] text-muted-foreground">Current usage from metrics-server.</p>
      <PodCharts cluster={cluster} namespace={namespace} name={name} />
      {gpu && <PodGpus cluster={cluster} namespace={namespace} name={name} running={running} />}
    </section>
  )
}

/**
 * PodOverview is the rich Pod detail (spec §6.6): metrics slot, then
 * Properties, Pod Volumes, Init Containers, Containers and Events. Links
 * (namespace, controller, node, service account, referenced volumes)
 * navigate the pane with back history. Everything renders as React text.
 */
export function PodOverview({ paneId, objRef, object }: OverviewProps) {
  const nowMs = useNow()
  const usable = useClusterUsable(objRef.cluster)
  const types = useDiscovery(objRef.cluster, usable)?.types
  const events = useObjectEvents(objRef)
  const dock = useDockStore()
  const { readOnly } = useClusterGuards(objRef.cluster)
  // Nothing shows usage until the pod has loaded, so nothing is polled.
  const podMetrics = useNamespaceMetrics(objRef.cluster, [objRef.namespace], !!object)
  const containerMetrics = useContainerMetrics(objRef, !!object)
  const containerUsage = containerMetrics.usage

  if (!object) return <p className="p-3 text-xs text-muted-foreground">Loading…</p>

  const dockProps = {
    readOnly,
    onLogs: (c: string) => void dock.getState().openLogs(podTarget(objRef, object, c)),
    onShell: (c: string, command?: string[]) => void dock.getState().openExec({ ...podTarget(objRef, object, c), command }),
    onForward: (port: string) => useActionRequest.getState().open('forward', [objRef], port),
  }

  const now = new Date(nowMs)
  const meta = record(object.metadata)
  const spec = record(object.spec)
  const status = record(object.status)
  const namespace = str(meta.namespace) || objRef.namespace
  const labels = stringMap(meta.labels)
  const annotations = visibleAnnotations(meta)
  const owner = list(meta.ownerReferences).find((o) => o.controller === true)
  const ownerTarget = owner ? kindTarget(types, str(owner.apiVersion), str(owner.kind)) : null
  const node = str(spec.nodeName)
  const nodeTarget = kindTarget(types, 'v1', 'Node')
  const sa = str(spec.serviceAccountName) || str(spec.serviceAccount)
  const saTarget = kindTarget(types, 'v1', 'ServiceAccount')
  const podIPs = list(status.podIPs).map((p) => str(p.ip))
  const conditions = list(status.conditions)
  const tolerations = list(spec.tolerations)
  const affinities = nodeAffinityRules(spec)
  const phase = str(status.phase)
  const reason = str(status.reason)

  const open = (target: ReturnType<typeof kindTarget>, ns: string, name: string) =>
    target && name ? () => openObject(paneId, objRef.cluster, target, ns, name) : undefined
  const openRef: OpenRef = (kind, name) => open(kindTarget(types, 'v1', kind), namespace, name)

  const statuses = (field: string) => new Map(list(status[field]).map((s) => [str(s.name), s]))
  const initStatus = statuses('initContainerStatuses')
  const mainStatus = statuses('containerStatuses')
  const inits = list(spec.initContainers)
  const mains = list(spec.containers)
  const podName = str(meta.name) || objRef.name
  const podKey = `${namespace}/${podName}`
  const charts = (container: string) => (usable ? <ContainerCharts container={container} /> : null)

  return (
    <PodSeriesProvider cluster={objRef.cluster} namespace={namespace} name={podName}>
      <div className="grid gap-4 p-3 text-xs">
        <PodWarning cluster={objRef.cluster} namespace={objRef.namespace} name={objRef.name} uid={str(meta.uid)} mirrorUid={str(record(meta.annotations)['kubernetes.io/config.mirror'])} />
        <MetricsSlot cluster={objRef.cluster} namespace={namespace} name={podName} metrics={podMetrics} gpu={asksForNvidiaGpu(spec)} running={phase === 'Running'} />

        <Section title="Resources">
          <PodResourcesSection objRef={objRef} resourceVersion={str(meta.resourceVersion)} usage={podMetrics.usage?.[podKey]} />
          <p className="text-[11px] text-muted-foreground">Pod totals; each container's requests and limits are listed below.</p>
        </Section>

        <Section title="Properties">
          <PropertiesTable>
            <Prop label="Created">{formatTimestamp(str(meta.creationTimestamp), now)}</Prop>
            <Prop label="Name">{str(meta.name) || objRef.name}</Prop>
            <Prop label="Namespace">
              {namespace ? <LinkCell text={namespace} onOpen={() => openNamespace(paneId, namespace)} /> : null}
            </Prop>
            <Prop label="Labels">
              {labels.length > 0 ? (
                <Collapsible label={count(labels.length, 'Label')}>
                  <KeyValueChips entries={labels} />
                </Collapsible>
              ) : null}
            </Prop>
            <Prop label="Annotations">
              {annotations.length > 0 ? (
                <Collapsible label={count(annotations.length, 'Annotation')}>
                  <KeyValueChips entries={annotations} />
                </Collapsible>
              ) : null}
            </Prop>
            <Prop label="Controlled By">
              {owner ? (
                <LinkCell
                  text={`${str(owner.kind)} ${str(owner.name)}`}
                  onOpen={open(ownerTarget, namespace, str(owner.name))}
                />
              ) : null}
            </Prop>
            <Prop label="Status">
              {phase ? (
                <span className={cn('font-medium', PHASE_CLASS[phase])}>
                  {phase}
                  {reason ? ` (${reason})` : ''}
                </span>
              ) : null}
            </Prop>
            <Prop label="Message">{str(status.message)}</Prop>
            <Prop label="Node">{node ? <LinkCell text={node} onOpen={open(nodeTarget, '', node)} /> : null}</Prop>
            <Prop label="Pod IP">{str(status.podIP)}</Prop>
            <Prop label="Pod IPs">{podIPs.length > 0 ? podIPs.join(', ') : ''}</Prop>
            <Prop label="Host IP">{str(status.hostIP)}</Prop>
            <Prop label="Service Account">{sa ? <LinkCell text={sa} onOpen={open(saTarget, namespace, sa)} /> : null}</Prop>
            <Prop label="Priority Class">{str(spec.priorityClassName)}</Prop>
            <Prop label="QoS Class">{str(status.qosClass)}</Prop>
            <Prop label="Conditions">
              {conditions.length > 0 ? (
                <ul aria-label="Conditions" className="flex flex-wrap gap-1">
                  {conditions.map((c) => {
                    const ok = str(c.status) === 'True'
                    const tip = [`${str(c.type)}: ${str(c.status)}`, str(c.reason), str(c.message), formatTimestamp(str(c.lastTransitionTime), now)]
                      .filter(Boolean)
                      .join(' · ')
                    return (
                      <Chip
                        key={str(c.type)}
                        title={tip}
                        data-status={str(c.status)}
                        className={cn(ok ? 'border-status-ok/50 text-status-ok' : 'text-muted-foreground opacity-60')}
                      >
                        {str(c.type)}
                      </Chip>
                    )
                  })}
                </ul>
              ) : null}
            </Prop>
            <Prop label="Node Selector">
              {stringMap(spec.nodeSelector).length > 0 ? <KeyValueChips entries={stringMap(spec.nodeSelector)} /> : null}
            </Prop>
            <Prop label="Tolerations">
              {tolerations.length > 0 ? (
                <Collapsible label={count(tolerations.length, 'Toleration')}>
                  <ul className="grid gap-0.5 font-mono">
                    {tolerations.map((t, i) => (
                      <li key={i}>{toleration(t)}</li>
                    ))}
                  </ul>
                </Collapsible>
              ) : null}
            </Prop>
            <Prop label="Node Affinities">
              {affinities.length > 0 ? (
                <Collapsible label={count(affinities.length, 'Node Affinity', 'Node Affinities')}>
                  <ul className="grid gap-0.5 font-mono">
                    {affinities.map((a, i) => (
                      <li key={i}>{a}</li>
                    ))}
                  </ul>
                </Collapsible>
              ) : null}
            </Prop>
          </PropertiesTable>
        </Section>

        <Section title="Pod Volumes">
          <VolumesSection volumes={list(spec.volumes)} openRef={openRef} />
        </Section>

        {inits.length > 0 && (
          <Section title="Init Containers">
            {inits.map((c) => (
              <ContainerSection key={str(c.name)} spec={c} status={initStatus.get(str(c.name))} usage={containerUsage?.[str(c.name)]} charts={record(record(initStatus.get(str(c.name))).state).terminated ? null : charts(str(c.name))} init now={now} {...dockProps} />
            ))}
          </Section>
        )}

        <Section title="Containers">
          {/* With both failing, the metrics slot above already says why. */}
          {containerMetrics.error && !podMetrics.error && (
            <p className="text-status-warn">Container usage unavailable: {containerMetrics.error.message}</p>
          )}
          {mains.length === 0 ? (
            <p className="text-muted-foreground">No containers</p>
          ) : (
            mains.map((c) => (
              <ContainerSection key={str(c.name)} spec={c} status={mainStatus.get(str(c.name))} usage={containerUsage?.[str(c.name)]} charts={charts(str(c.name))} init={false} now={now} {...dockProps} />
            ))
          )}
        </Section>

        <Section title="Events">
          <EventList items={events.items} error={events.error} />
        </Section>
      </div>
    </PodSeriesProvider>
  )
}
