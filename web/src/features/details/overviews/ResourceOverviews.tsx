import { ArrowRight, ArrowRightLeft, Globe, KeyRound, Lock, Server, ShieldCheck } from 'lucide-react'
import { useEffect, useState } from 'react'
import { parse as parseYaml } from 'yaml'
import { useTransport } from '@/app/spar'
import { Button } from '@/components/ui/button'
import { useActionRequest } from '@/features/actions/actionStore'
import { READ_ONLY_TOOLTIP, useClusterGuards } from '@/features/actions/useClusterGuards'
import { useClusterUsable } from '@/features/clusters/useClusterUsable'
import { NodeCharts } from '@/features/metrics/MetricsCharts'
import { NodeGpus } from '@/features/gpu/GpuPanel'
import { hasNvidiaGpu } from '@/features/gpu/nvidia'
import { useStorageSummary } from '@/features/storage/useStorageSummary'
import { usedFraction, volumeLevel } from '@/features/storage/volumeUsage'
import { formatAge, useNow } from '@/lib/age'
import { isAccelerator } from '@/lib/accelerators'
import { formatBytes } from '@/lib/quantity'
import { toSparError } from '@/transport/transport'
import type { ObjectRef } from '@/transport/types'
import { UsageBar } from '../ResourcesCard'
import { resourceVersionOf } from '../useObjectSubscription'
import { Overview } from '../Overview'
import { list, record, str, strings, type Obj } from '../fields'
import { Collapsible } from './Collapsible'
import { TCP_ONLY_TOOLTIP } from './ContainerSection'
import { KeyValueEditor } from './KeyValueEditor'
import { Badge, Section, SelectedPods, Stat, Summary, type Tone } from './kit'
import { selectorString } from './kitFormat'
import { count, toleration } from './podFormat'
import { Chip, Prop, PropertiesTable } from './PropertiesTable'
import type { OverviewProps } from './registry'

const SERVICES = { group: '', version: 'v1', resource: 'services' }
const PVCS = { group: '', version: 'v1', resource: 'persistentvolumeclaims' }
const PVS = { group: '', version: 'v1', resource: 'persistentvolumes' }

export const EXTERNAL_NAME_TOOLTIP = 'An ExternalName service has no pods to forward to'

function Link({ label, onClick }: { label: string; onClick(): void }) {
  return (
    <button type="button" className="font-mono text-primary underline-offset-2 hover:underline" onClick={onClick}>
      {label}
    </button>
  )
}

function Chips({ values }: { values: string[] }) {
  if (values.length === 0) return null
  return (
    <ul className="flex flex-wrap gap-1">
      {values.map((v) => (
        <Chip key={v}>{v}</Chip>
      ))}
    </ul>
  )
}

// ---- Network -------------------------------------------------------------

/**
 * ServiceOverview: type and addresses, each port mapped to its target port
 * (and node port), the selector and the live pods it routes to.
 */
export function ServiceOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  const { readOnly } = useClusterGuards(objRef.cluster)
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const type = str(spec.type) || 'ClusterIP'
  const ingress = list(record(record(object.status).loadBalancer).ingress)
  const external = [...ingress.map((i) => str(i.hostname) || str(i.ip)), ...strings(spec.externalIPs)].filter(Boolean)
  const ports = list(spec.ports)
  const selector = selectorString(spec.selector)
  const headless = str(spec.clusterIP) === 'None'
  const lbPending = type === 'LoadBalancer' && external.length === 0

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone="info" icon={type === 'LoadBalancer' ? Globe : Server} label={headless ? 'Headless' : type} title={`spec.type: ${type}`} />
          {lbPending && <Badge tone="warn" label="Address pending" title="The load balancer has no external address yet" />}
          {external.length > 0 && <Badge tone="ok" icon={Globe} label={external[0]} title={`External: ${external.join(', ')}`} />}
          <Stat label="Ports" value={ports.length} />
        </Summary>
      }
    >
      <Section title="Service Properties">
        <PropertiesTable>
          <Prop label="Cluster IP">{headless ? 'None (headless)' : strings(spec.clusterIPs).join(', ') || str(spec.clusterIP)}</Prop>
          <Prop label="External">{external.join(', ')}</Prop>
          <Prop label="External name">{str(spec.externalName)}</Prop>
          <Prop label="Session affinity">{str(spec.sessionAffinity) !== 'None' ? str(spec.sessionAffinity) : ''}</Prop>
          <Prop label="Traffic policy">{str(spec.externalTrafficPolicy)}</Prop>
          <Prop label="IP families">{strings(spec.ipFamilies).join(', ')}</Prop>
          <Prop label="Selector">
            <Chips values={selector ? selector.split(',') : []} />
          </Prop>
        </PropertiesTable>
      </Section>
      {ports.length > 0 && (
        <Section title="Ports">
          <ul className="grid gap-1" aria-label="Ports">
            {ports.map((p, i) => {
              const proto = str(p.protocol) || 'TCP'
              const text = `${str(p.name) ? `${str(p.name)}: ` : ''}${str(p.port)}/${proto}`
              const refusal =
                type === 'ExternalName' ? EXTERNAL_NAME_TOOLTIP : proto !== 'TCP' ? TCP_ONLY_TOOLTIP : readOnly ? READ_ONLY_TOOLTIP : undefined
              return (
                <li key={i} className="flex flex-wrap items-center gap-1.5 font-mono">
                  {str(p.name) && <span className="text-muted-foreground">{str(p.name)}:</span>}
                  <span>
                    {str(p.port)}/{proto}
                  </span>
                  <ArrowRight aria-label="to target port" className="size-3 text-muted-foreground" />
                  <span title="Target port on the pods">{str(p.targetPort ?? p.port)}</span>
                  {p.nodePort !== undefined && <span className="text-muted-foreground">(node port {str(p.nodePort)})</span>}
                  {str(p.appProtocol) && <span className="text-muted-foreground">{str(p.appProtocol)}</span>}
                  <span className="inline-flex font-sans" title={refusal}>
                    <Button
                      size="xs"
                      variant="outline"
                      disabled={!!refusal}
                      aria-label={`Forward… ${text}`}
                      onClick={() => useActionRequest.getState().open('forward', [objRef], str(p.name) || str(p.port))}
                    >
                      <ArrowRightLeft aria-hidden />
                      Forward…
                    </Button>
                  </span>
                </li>
              )
            })}
          </ul>
        </Section>
      )}
      <Section title="Pods">
        <SelectedPods cluster={objRef.cluster} namespace={objRef.namespace} selector={selector} onSelect={onSelect} />
      </Section>
    </Overview>
  )
}

/** backendText renders an Ingress backend: service:port or a resource. */
function backendText(b: Obj): { service: string; text: string } {
  const svc = record(b.service)
  if (str(svc.name)) {
    const port = record(svc.port)
    return { service: str(svc.name), text: `${str(svc.name)}:${str(port.name) || str(port.number)}` }
  }
  const res = record(b.resource)
  return { service: '', text: str(res.kind) ? `${str(res.kind)} ${str(res.name)}` : '' }
}

/**
 * IngressOverview: class, addresses, TLS hosts and every rule as
 * host + path → backend, with backend Services as links.
 */
export function IngressOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const addresses = list(record(record(object.status).loadBalancer).ingress).map((i) => str(i.hostname) || str(i.ip)).filter(Boolean)
  const tls = list(spec.tls)
  const tlsHosts = new Set(tls.flatMap((t) => strings(t.hosts)))
  const rules = list(spec.rules)
  const def = record(spec.defaultBackend)
  const openService = (name: string) => onSelect({ cluster: objRef.cluster, gvr: SERVICES, namespace: objRef.namespace, name })

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          {str(spec.ingressClassName) && <Badge tone="info" label={str(spec.ingressClassName)} title="Ingress class" />}
          {addresses.length > 0 ? (
            <Badge tone="ok" icon={Globe} label={addresses[0]} title={`Address: ${addresses.join(', ')}`} />
          ) : (
            <Badge tone="warn" label="No address yet" title="The ingress controller has not assigned an address" />
          )}
          {tls.length > 0 && <Badge tone="ok" icon={Lock} label="TLS" title={`TLS for ${[...tlsHosts].join(', ') || 'all hosts'}`} />}
          <Stat label="Rules" value={rules.length} />
        </Summary>
      }
    >
      <Section title="Rules">
        <ul className="grid gap-2" aria-label="Rules">
          {rules.map((r, i) => {
            const host = str(r.host) || '*'
            return (
              <li key={i} className="grid gap-1 rounded border p-2">
                <span className="flex items-center gap-1 font-mono font-semibold">
                  {tlsHosts.has(host) && <Lock aria-label="TLS" className="size-3 text-status-ok" />}
                  {host}
                </span>
                {list(record(r.http).paths).map((p, j) => {
                  const b = backendText(record(p.backend))
                  return (
                    <span key={j} className="flex flex-wrap items-center gap-1.5 font-mono">
                      <span title={`pathType: ${str(p.pathType)}`}>{str(p.path) || '/'}</span>
                      <ArrowRight aria-label="routes to" className="size-3 text-muted-foreground" />
                      {b.service ? <Link label={b.text} onClick={() => openService(b.service)} /> : <span>{b.text}</span>}
                    </span>
                  )
                })}
              </li>
            )
          })}
        </ul>
        {Object.keys(def).length > 0 && (
          <p className="flex items-center gap-1.5">
            <span className="text-muted-foreground">Default backend</span>
            {backendText(def).service ? (
              <Link label={backendText(def).text} onClick={() => openService(backendText(def).service)} />
            ) : (
              <span className="font-mono">{backendText(def).text}</span>
            )}
          </p>
        )}
      </Section>
      {tls.length > 0 && (
        <Section title="TLS">
          <ul className="grid gap-1">
            {tls.map((t, i) => (
              <li key={i} className="flex flex-wrap gap-x-2">
                <span className="font-mono">{strings(t.hosts).join(', ') || '*'}</span>
                <span className="text-muted-foreground">secret {str(t.secretName) || '(controller default)'}</span>
              </li>
            ))}
          </ul>
        </Section>
      )}
    </Overview>
  )
}

function peerText(p: Obj): string {
  if (p.ipBlock) {
    const b = record(p.ipBlock)
    return `${str(b.cidr)}${strings(b.except).length ? ` except ${strings(b.except).join(', ')}` : ''}`
  }
  const parts: string[] = []
  if (p.namespaceSelector) parts.push(`namespaces ${selectorString(p.namespaceSelector) || '(all)'}`)
  if (p.podSelector) parts.push(`pods ${selectorString(p.podSelector) || '(all)'}`)
  return parts.join(' and ')
}

function portsText(ports: unknown): string {
  return list(ports)
    .map((p) => `${str(p.port) || 'any'}${p.endPort ? `-${str(p.endPort)}` : ''}/${str(p.protocol) || 'TCP'}`)
    .join(', ')
}

/**
 * NetworkPolicyOverview: which pods it applies to and each ingress/egress
 * rule as peers + ports, in words.
 */
export function NetworkPolicyOverview(props: OverviewProps) {
  const { object } = props
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const types = strings(spec.policyTypes)
  const ingress = list(spec.ingress)
  const egress = list(spec.egress)
  const rules = (title: string, items: Obj[], dir: 'from' | 'to') => (
    <Section title={title}>
      {items.length === 0 ? (
        <p className="text-muted-foreground">{`No ${title.toLowerCase()} rules: all ${title.toLowerCase()} traffic is denied for these pods.`}</p>
      ) : (
        <ul className="grid gap-1">
          {items.map((r, i) => {
            const peers = list(r[dir]).map(peerText)
            const ports = portsText(r.ports)
            return (
              <li key={i} className="rounded border p-2">
                {`Allow ${dir} ${peers.length ? peers.join('; ') : 'anywhere'}${ports ? ` on ${ports}` : ' on all ports'}`}
              </li>
            )
          })}
        </ul>
      )}
    </Section>
  )
  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone="info" icon={ShieldCheck} label={types.join(' + ') || 'Ingress'} title="policyTypes" />
          <Stat label="Ingress rules" value={ingress.length} />
          <Stat label="Egress rules" value={egress.length} />
        </Summary>
      }
    >
      <Section title="Applies To">
        <p>{selectorString(spec.podSelector) ? <span className="font-mono">{selectorString(spec.podSelector)}</span> : 'Every pod in the namespace'}</p>
      </Section>
      {(types.length === 0 || types.includes('Ingress')) && rules('Ingress', ingress, 'from')}
      {types.includes('Egress') && rules('Egress', egress, 'to')}
    </Overview>
  )
}

// ---- Config and storage -----------------------------------------------------

/**
 * ConfigMapOverview: every key with its value (multi-line values in a
 * block, long ones collapsed), editable one at a time, and binary keys with
 * their size.
 */
export function ConfigMapOverview(props: OverviewProps) {
  const { objRef, object } = props
  if (!object) return <Overview {...props} />
  const values = new Map(Object.entries(record(object.data)).map(([k, v]) => [k, str(v)]))
  const keys = [...values.keys()]
  const binary = Object.entries(record(object.binaryData))
  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Stat label="Keys" value={keys.length + binary.length} />
          {object.immutable === true && <Badge tone="idle" icon={Lock} label="Immutable" title="data cannot be changed" />}
        </Summary>
      }
    >
      <Section title="Data">
        {keys.length === 0 && binary.length === 0 && <p className="text-muted-foreground">No data</p>}
        <KeyValueEditor
          key={JSON.stringify(objRef)}
          objRef={objRef}
          secret={false}
          keys={keys}
          values={values}
          resourceVersion={resourceVersionOf(object)}
          immutable={object.immutable === true}
        />
        {binary.length > 0 && (
          <ul className="grid gap-2" aria-label="Binary keys">
            {binary.map(([k, v]) => (
              <li key={k} className="flex gap-2">
                <span className="font-mono font-semibold">{k}</span>
                <span className="text-muted-foreground">binary, about {Math.floor((str(v).length * 3) / 4)} bytes (read-only)</span>
              </li>
            ))}
          </ul>
        )}
      </Section>
    </Overview>
  )
}

interface SecretShape {
  type: string
  keys: string[]
  immutable: boolean
}

/** Type, key names and immutable of a Secret's masked YAML; values are dropped. */
function secretShape(yaml: string): SecretShape {
  const doc = record(parseYaml(yaml))
  return {
    type: str(doc.type) || 'Opaque',
    keys: [...Object.keys(record(doc.data)), ...Object.keys(record(doc.stringData))],
    immutable: doc.immutable === true,
  }
}

/**
 * useSecretShape loads the masked Secret through Get (never revealSecret):
 * the live object is metadata only. Reloads when its resourceVersion moves;
 * a failed reload keeps the last shape of the same object beside the error.
 */
function useSecretShape(objRef: ObjectRef, object: Record<string, unknown> | null) {
  const transport = useTransport()
  const usable = useClusterUsable(objRef.cluster)
  const id = JSON.stringify(objRef)
  const rv = object ? resourceVersionOf(object) : null
  const loaded = object !== null
  const [state, setState] = useState<{ id: string; shape?: SecretShape; error?: string }>({ id: '' })

  useEffect(() => {
    if (!loaded || !usable) return
    let live = true
    const fail = (error: string) => setState((s) => ({ id, shape: s.id === id ? s.shape : undefined, error }))
    transport.call('Get', JSON.parse(id) as ObjectRef, { revealSecret: false }).then(
      (obj) => {
        if (!live) return
        if (!obj) return fail('the object was not returned')
        try {
          setState({ id, shape: secretShape(obj.yaml) })
        } catch {
          // A parser error quotes the document: don't show it.
          fail('its YAML could not be read')
        }
      },
      (e: unknown) => live && fail(toSparError(e).message),
    )
    return () => {
      live = false
    }
  }, [transport, id, rv, loaded, usable])

  return state.id === id ? state : { id }
}

/**
 * SecretOverview: type and key names, from a masked Get. Values are fetched
 * only when the user asks to show them (see KeyValueEditor).
 */
export function SecretOverview(props: OverviewProps) {
  const { objRef, object } = props
  const { shape, error } = useSecretShape(objRef, object)
  if (!object) return <Overview {...props} />
  return (
    <Overview
      {...props}
      summary={
        shape && (
          <Summary>
            <Badge tone="info" icon={KeyRound} label={shape.type} title="Secret type" />
            <Stat label="Keys" value={shape.keys.length} />
            {shape.immutable && <Badge tone="idle" icon={Lock} label="Immutable" title="data cannot be changed" />}
          </Summary>
        )
      }
    >
      <Section title="Keys">
        {error && (
          <p role="alert" className="text-status-error">
            Could not load the keys: {error}
          </p>
        )}
        {!shape ? (
          !error && <p className="text-muted-foreground">Loading keys…</p>
        ) : (
          <>
            {shape.keys.length === 0 && <p className="text-muted-foreground">No keys</p>}
            {/* Kept with no keys too: an open draft outlives its key. */}
            <KeyValueEditor
              key={JSON.stringify(objRef)}
              objRef={objRef}
              secret
              keys={shape.keys}
              immutable={shape.immutable}
              resourceVersion={resourceVersionOf(object)}
            />
          </>
        )}
      </Section>
    </Overview>
  )
}

const PHASE_TONE: Record<string, Tone> = { Bound: 'ok', Available: 'ok', Pending: 'warn', Released: 'warn', Lost: 'error', Failed: 'error' }

/** How full the mounted claim's filesystem is, or why that is unknown. */
function ClaimUsage({ objRef }: { objRef: ObjectRef }) {
  const { data, error } = useStorageSummary(objRef.cluster, [objRef.namespace])
  const usage = data?.volumes[`${objRef.namespace}/${objRef.name}`]
  if (!usage) {
    const why = data
      ? data.usageError || 'Not reported: usage is known only while a running pod mounts the claim.'
      : error
        ? `Could not load usage: ${error.message}`
        : 'Loading usage…'
    return <p className="text-muted-foreground">{why}</p>
  }
  return (
    <div className="grid gap-1">
      <span className="flex flex-wrap items-center gap-2">
        <span className="tabular-nums">
          {formatBytes(usage.usedBytes)} used of {formatBytes(usage.capacityBytes)} ({formatBytes(usage.availableBytes)} free)
        </span>
        <UsageBar fraction={usedFraction(usage)} label="Volume" what="used" levelOf={volumeLevel} />
      </span>
      {!!usage.inodes && (
        <span className="text-muted-foreground tabular-nums">
          Inodes: {usage.inodesUsed ?? 0} of {usage.inodes} used
        </span>
      )}
    </div>
  )
}

/** PVCOverview: phase, requested versus actual capacity, usage, class, modes and the bound volume. */
export function PVCOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const status = record(object.status)
  const phase = str(status.phase) || 'Pending'
  const requested = str(record(record(spec.resources).requests).storage)
  const actual = str(record(status.capacity).storage)
  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone={PHASE_TONE[phase] ?? 'idle'} label={phase} title="status.phase" />
          <Stat label="Capacity" value={actual || requested || '—'} title={requested && actual !== requested ? `Requested ${requested}` : undefined} />
        </Summary>
      }
    >
      <Section title="Usage">
        {str(spec.volumeMode) === 'Block' ? (
          <p className="text-muted-foreground">Raw block volumes do not report usage.</p>
        ) : (
          <ClaimUsage objRef={objRef} />
        )}
      </Section>
      <Section title="Claim Properties">
        <PropertiesTable>
          <Prop label="Requested">{requested}</Prop>
          <Prop label="Capacity">{actual}</Prop>
          <Prop label="Storage class">{str(spec.storageClassName)}</Prop>
          <Prop label="Access modes">{strings(status.accessModes ?? spec.accessModes).join(', ')}</Prop>
          <Prop label="Volume mode">{str(spec.volumeMode)}</Prop>
          <Prop label="Volume">
            {str(spec.volumeName) ? (
              <Link label={str(spec.volumeName)} onClick={() => onSelect({ cluster: objRef.cluster, gvr: PVS, namespace: '', name: str(spec.volumeName) })} />
            ) : null}
          </Prop>
        </PropertiesTable>
      </Section>
    </Overview>
  )
}

/** PVOverview: phase, capacity, class, reclaim policy, source and the claim bound to it. */
export function PVOverview(props: OverviewProps) {
  const { objRef, object, onSelect } = props
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const phase = str(record(object.status).phase)
  const claim = record(spec.claimRef)
  const source = Object.keys(spec).find((k) =>
    ['csi', 'hostPath', 'nfs', 'local', 'awsElasticBlockStore', 'gcePersistentDisk', 'azureDisk', 'azureFile', 'iscsi', 'fc', 'cephfs', 'rbd'].includes(k),
  )
  const csi = record(spec.csi)
  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone={PHASE_TONE[phase] ?? 'idle'} label={phase || 'Unknown'} title="status.phase" />
          <Stat label="Capacity" value={str(record(spec.capacity).storage) || '—'} />
        </Summary>
      }
    >
      <Section title="Volume Properties">
        <PropertiesTable>
          <Prop label="Storage class">{str(spec.storageClassName)}</Prop>
          <Prop label="Access modes">{strings(spec.accessModes).join(', ')}</Prop>
          <Prop label="Reclaim policy">{str(spec.persistentVolumeReclaimPolicy)}</Prop>
          <Prop label="Volume mode">{str(spec.volumeMode)}</Prop>
          <Prop label="Source">{source ? (source === 'csi' ? `CSI ${str(csi.driver)} (${str(csi.volumeHandle)})` : source) : ''}</Prop>
          <Prop label="Claim">
            {str(claim.name) ? (
              <Link
                label={`${str(claim.namespace)}/${str(claim.name)}`}
                onClick={() => onSelect({ cluster: objRef.cluster, gvr: PVCS, namespace: str(claim.namespace), name: str(claim.name) })}
              />
            ) : null}
          </Prop>
        </PropertiesTable>
      </Section>
    </Overview>
  )
}

// ---- Cluster ---------------------------------------------------------------

/**
 * NodeOverview (the Resources card above it shows capacity and requests):
 * readiness, schedulability, pressure conditions, taints, addresses, the
 * kubelet and OS, and node labels that matter (zone, instance type).
 */
export function NodeOverview(props: OverviewProps) {
  const { object } = props
  const now = useNow()
  if (!object) return <Overview {...props} />
  const spec = record(object.spec)
  const status = record(object.status)
  const info = record(status.nodeInfo)
  const labels = record(record(object.metadata).labels)
  const conds = list(status.conditions)
  const ready = conds.find((c) => str(c.type) === 'Ready')
  const pressures = conds.filter((c) => str(c.type) !== 'Ready' && str(c.status) === 'True')
  const taints = list(spec.taints)
  const roles = Object.keys(labels)
    .filter((k) => k.startsWith('node-role.kubernetes.io/'))
    .map((k) => k.slice('node-role.kubernetes.io/'.length) || 'node')
  const gpu = Object.entries(record(status.allocatable)).filter(([k]) => isAccelerator(k))
  const heartbeat = str(ready?.lastHeartbeatTime)

  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge
            tone={str(ready?.status) === 'True' ? 'ok' : 'error'}
            label={str(ready?.status) === 'True' ? 'Ready' : 'Not ready'}
            title={str(ready?.message) || 'Ready condition'}
          />
          {spec.unschedulable === true && <Badge tone="warn" label="Cordoned" title="spec.unschedulable: no new pods are scheduled" />}
          {pressures.map((c) => (
            <Badge key={str(c.type)} tone="warn" label={str(c.type)} title={str(c.message)} />
          ))}
          {roles.map((r) => (
            <Badge key={r} tone="info" label={r} title="Node role" />
          ))}
          {taints.length > 0 && <Stat label="Taints" value={taints.length} title={taints.map(toleration).join('\n')} />}
          {gpu.length > 0 && <Stat label="GPUs" value={gpu.reduce((a, [, v]) => a + (Number(str(v)) || 0), 0)} title={gpu.map(([k, v]) => `${k}: ${str(v)}`).join('\n')} />}
        </Summary>
      }
    >
      <Section title="Usage over time">
        <NodeCharts cluster={props.objRef.cluster} name={props.objRef.name} />
      </Section>
      {(hasNvidiaGpu(status.allocatable) || hasNvidiaGpu(status.capacity)) && (
        <Section title="GPUs">
          <NodeGpus cluster={props.objRef.cluster} name={props.objRef.name} />
        </Section>
      )}
      <Section title="Node Properties">
        <PropertiesTable>
          <Prop label="Addresses">{list(status.addresses).map((a) => `${str(a.type)} ${str(a.address)}`).join(' · ')}</Prop>
          <Prop label="Zone">{str(labels['topology.kubernetes.io/zone'])}</Prop>
          <Prop label="Instance type">{str(labels['node.kubernetes.io/instance-type'])}</Prop>
          <Prop label="Kubelet">{str(info.kubeletVersion)}</Prop>
          <Prop label="OS">{[str(info.osImage), str(info.architecture)].filter(Boolean).join(', ')}</Prop>
          <Prop label="Kernel">{str(info.kernelVersion)}</Prop>
          <Prop label="Runtime">{str(info.containerRuntimeVersion)}</Prop>
          <Prop label="Pod CIDR">{strings(spec.podCIDRs).join(', ') || str(spec.podCIDR)}</Prop>
          <Prop label="Provider ID">{str(spec.providerID)}</Prop>
          <Prop label="Last heartbeat">{heartbeat ? `${formatAge(new Date(heartbeat), new Date(now))} ago` : ''}</Prop>
        </PropertiesTable>
      </Section>
      {taints.length > 0 && (
        <Section title="Taints">
          <ul className="flex flex-wrap gap-1">
            {taints.map((t, i) => (
              <Chip key={i}>{`${str(t.key)}${str(t.value) ? `=${str(t.value)}` : ''}:${str(t.effect)}`}</Chip>
            ))}
          </ul>
        </Section>
      )}
      <Section title="Images">
        <Collapsible label={count(list(status.images).length, 'image')}>
          <ul className="grid gap-0.5 font-mono">
            {list(status.images).map((img, i) => (
              <li key={i} className="truncate" title={strings(img.names).join('\n')}>
                {strings(img.names).find((x) => !x.includes('@sha256')) ?? strings(img.names)[0]}
              </li>
            ))}
          </ul>
        </Collapsible>
      </Section>
    </Overview>
  )
}

/** NamespaceOverview: phase and, when terminating, what blocks deletion. */
export function NamespaceOverview(props: OverviewProps) {
  const { object } = props
  if (!object) return <Overview {...props} />
  const phase = str(record(object.status).phase) || 'Active'
  const finalizers = strings(record(object.spec).finalizers)
  return (
    <Overview
      {...props}
      summary={
        <Summary>
          <Badge tone={phase === 'Active' ? 'ok' : 'warn'} label={phase} title="status.phase" />
          {finalizers.length > 0 && phase !== 'Active' && <Stat label="Finalizers" value={finalizers.length} title={finalizers.join('\n')} />}
        </Summary>
      }
    >
      {finalizers.length > 0 && (
        <Section title="Finalizers">
          <ul className="flex flex-wrap gap-1">
            {finalizers.map((f) => (
              <Chip key={f}>{f}</Chip>
            ))}
          </ul>
        </Section>
      )}
    </Overview>
  )
}

