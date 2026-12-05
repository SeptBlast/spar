import { formatTimestamp } from '@/lib/time'
import type { ContainerState, ObjectRef } from '@/transport/types'
import { list, num, record, str, strings, type Obj } from '../fields'

/**
 * Pure formatting of Pod fields for the Pod detail (spec §6.6). Every
 * function returns plain text that the components render as React text.
 */

/** Long chip values are cut; the full text is in the title. */
export const CHIP_MAX = 80

// A leading '=' is excluded: zsh expands `=cmd` to the command's path.
const SAFE_WORD = /^[A-Za-z0-9_./:@,+%-][A-Za-z0-9_./:@=,+%-]*$/

/**
 * containerState reads one container's status the way the Pods table's
 * circles do (spec §6.5), so the detail uses the same colour rules.
 */
export function containerState(spec: Obj, status: Obj | undefined, init: boolean): ContainerState {
  const cs: ContainerState = {
    name: str(spec.name),
    init,
    sidecar: init && str(spec.restartPolicy) === 'Always',
    state: '',
    ready: false,
    reason: '',
    exitCode: 0,
    restarts: 0,
  }
  if (!status) return cs
  cs.ready = status.ready === true
  cs.restarts = num(status.restartCount, 0)
  const st = record(status.state)
  if (st.running) cs.state = 'running'
  else if (st.waiting) {
    cs.state = 'waiting'
    cs.reason = str(record(st.waiting).reason)
  } else if (st.terminated) {
    const t = record(st.terminated)
    cs.state = 'terminated'
    cs.reason = str(t.reason)
    cs.exitCode = num(t.exitCode, 0)
  }
  return cs
}

/**
 * describeState renders a container state object (`state` or `lastState`)
 * as one line: kind, reason, exit code, started and finished times.
 */
export function describeState(state: Obj, now: Date, ready?: boolean): string {
  const at = (label: string, t: unknown) => {
    const s = formatTimestamp(str(t), now)
    return s ? `${label} ${s}` : ''
  }
  if (state.running) {
    const r = record(state.running)
    return [ready === undefined ? 'Running' : `Running, ${ready ? 'ready' : 'not ready'}`, at('started', r.startedAt)]
      .filter(Boolean)
      .join(', ')
  }
  if (state.waiting) {
    const w = record(state.waiting)
    return [`Waiting${str(w.reason) ? `: ${str(w.reason)}` : ''}`, str(w.message)].filter(Boolean).join(', ')
  }
  if (state.terminated) {
    const t = record(state.terminated)
    return [
      `Terminated${str(t.reason) ? `: ${str(t.reason)}` : ''}`,
      `exit code ${num(t.exitCode, 0)}`,
      str(t.signal) && `signal ${str(t.signal)}`,
      at('started', t.startedAt),
      at('finished', t.finishedAt),
    ]
      .filter(Boolean)
      .join(', ')
  }
  return ''
}

/** shellJoin joins argv for display, quoting empty or whitespace-bearing words. */
export function shellJoin(argv: string[]): string {
  return argv.map((a) => (a === '' || /\s/.test(a) ? JSON.stringify(a) : a)).join(' ')
}

/**
 * envReference describes a valueFrom: only the reference, never the
 * referenced value (spec §6.6).
 */
export function envReference(valueFrom: Obj): string {
  if (valueFrom.secretKeyRef) {
    const r = record(valueFrom.secretKeyRef)
    return `secretKeyRef: ${str(r.name)}/${str(r.key)}`
  }
  if (valueFrom.configMapKeyRef) {
    const r = record(valueFrom.configMapKeyRef)
    return `configMapKeyRef: ${str(r.name)}/${str(r.key)}`
  }
  if (valueFrom.fieldRef) return `fieldRef: ${str(record(valueFrom.fieldRef).fieldPath)}`
  if (valueFrom.resourceFieldRef) {
    const r = record(valueFrom.resourceFieldRef)
    const c = str(r.containerName)
    return `resourceFieldRef: ${c ? `${c}/` : ''}${str(r.resource)}`
  }
  if (valueFrom.fileKeyRef) {
    const r = record(valueFrom.fileKeyRef)
    return `fileKeyRef: ${str(r.volumeName)}/${str(r.path)}#${str(r.key)}`
  }
  return 'valueFrom'
}

/** envFromSource describes one envFrom entry: its source and prefix. */
export function envFromSource(src: Obj): string {
  const prefix = str(src.prefix) ? ` (prefix ${str(src.prefix)})` : ''
  if (src.configMapRef) return `configMapRef: ${str(record(src.configMapRef).name)}${prefix}`
  if (src.secretRef) return `secretRef: ${str(record(src.secretRef).name)}${prefix}`
  return `unknown${prefix}`
}

/**
 * probeHandler describes a probe's handler: `exec <command>`,
 * `http-get <scheme>://<host>:<port><path>`, `tcp <host>:<port>` or
 * `grpc <host>:<port>[ service]`.
 */
export function probeHandler(probe: Obj): string {
  const exec = record(probe.exec)
  if (probe.exec) return `exec ${strings(exec.command).join(' ')}`.trimEnd()
  if (probe.httpGet) {
    const h = record(probe.httpGet)
    const scheme = (str(h.scheme) || 'HTTP').toLowerCase()
    const path = str(h.path) || '/'
    return `http-get ${scheme}://${str(h.host)}:${str(h.port)}${path.startsWith('/') ? path : `/${path}`}`
  }
  if (probe.tcpSocket) {
    const t = record(probe.tcpSocket)
    return `tcp ${str(t.host)}:${str(t.port)}`
  }
  if (probe.grpc) {
    const g = record(probe.grpc)
    const service = str(g.service)
    return `grpc :${str(g.port)}${service ? ` ${service}` : ''}`
  }
  return 'unknown handler'
}

/** toleration renders one toleration: "key Op[=value] :Effect for Ns". */
export function toleration(t: Obj): string {
  const key = str(t.key) || '*'
  const op = str(t.operator) || 'Equal'
  const value = str(t.value)
  const effect = str(t.effect)
  const secs = t.tolerationSeconds
  return `${key} ${op}${value ? `=${value}` : ''}${effect ? ` :${effect}` : ''}${typeof secs === 'number' ? ` for ${secs}s` : ''}`
}

/**
 * nodeAffinityRules lists a pod's node affinity: one line per required
 * selector term and one per weighted preference.
 */
export function nodeAffinityRules(spec: Obj): string[] {
  const na = record(record(spec.affinity).nodeAffinity)
  const required = list(record(na.requiredDuringSchedulingIgnoredDuringExecution).nodeSelectorTerms).map(
    (t) => `required: ${term(t)}`,
  )
  const preferred = list(na.preferredDuringSchedulingIgnoredDuringExecution).map(
    (p) => `preferred (weight ${num(p.weight, 0)}): ${term(record(p.preference))}`,
  )
  return [...required, ...preferred]
}

/** volumeType is a volume's source field (emptyDir, secret, ...). */
export function volumeType(v: Obj): string {
  return Object.keys(v).find((k) => k !== 'name') ?? 'unknown'
}

/** projectedSource describes one source of a projected volume. */
export function projectedSource(src: Obj): string {
  if (src.serviceAccountToken) {
    const t = record(src.serviceAccountToken)
    const extra = [str(t.audience) && `audience ${str(t.audience)}`, `expires ${num(t.expirationSeconds, 3607)}s`]
      .filter(Boolean)
      .join(', ')
    return `serviceAccountToken: ${str(t.path)} (${extra})`
  }
  if (src.configMap) return `configMap: ${str(record(src.configMap).name)}`
  if (src.secret) return `secret: ${str(record(src.secret).name)}`
  if (src.downwardAPI) return `downwardAPI: ${itemPaths(record(src.downwardAPI).items)}`
  if (src.clusterTrustBundle) return `clusterTrustBundle: ${str(record(src.clusterTrustBundle).path)}`
  return Object.keys(src)[0] ?? 'unknown'
}

/** shellQuote quotes a word for a POSIX shell when it needs it. */
export function shellQuote(s: string): string {
  return SAFE_WORD.test(s) ? s : `'${s.replaceAll("'", `'\\''`)}'`
}

/**
 * kubectlGetCommand is `kubectl get <type> <name> [-n <ns>] -o yaml
 * [--context <ctx>]` for an object. Pods read `pod`; other types use the
 * fully qualified plural (`deployments.apps`) so the command is exact.
 */
export function kubectlGetCommand(ref: ObjectRef, context: string): string {
  const type =
    ref.gvr.group === '' && ref.gvr.resource === 'pods'
      ? 'pod'
      : ref.gvr.group
        ? `${ref.gvr.resource}.${ref.gvr.group}`
        : ref.gvr.resource
  const parts = ['kubectl', 'get', type, shellQuote(ref.name)]
  if (ref.namespace) parts.push('-n', shellQuote(ref.namespace))
  parts.push('-o', 'yaml')
  // Always quoted: context names are free-form (ARNs, user text).
  if (context) parts.push('--context', `'${context.replaceAll("'", `'\\''`)}'`)
  return parts.join(' ')
}

export function truncate(s: string, max = CHIP_MAX): string {
  return s.length > max ? `${s.slice(0, max)}…` : s
}

/** count formats "<n> <noun>" with a plain plural: "1 Label", "4 Labels". */
export function count(n: number, singular: string, plural = `${singular}s`): string {
  return `${n} ${n === 1 ? singular : plural}`
}

function requirement(r: Obj): string {
  const values = strings(r.values)
  return `${str(r.key)} ${str(r.operator)}${values.length > 0 ? ` [${values.join(', ')}]` : ''}`
}

function term(t: Obj): string {
  return [...list(t.matchExpressions).map(requirement), ...list(t.matchFields).map((f) => `field ${requirement(f)}`)].join(', ')
}

export function itemPaths(items: unknown): string {
  return list(items)
    .map((i) => str(i.path))
    .filter(Boolean)
    .join(', ')
}
