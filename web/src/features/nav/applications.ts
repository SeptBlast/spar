import { compareText } from '@/lib/collate'
import type { RowState } from '@/state/rows'
import type { SparError } from '@/transport/transport'
import type { GVR, Row } from '@/transport/types'
import { APPLICATION_RESOURCES } from './navModel'

/** Grouping and health roll-up of the Applications view (spec §6.4). */

export type Health = 'ok' | 'warn' | 'error'
export type AppResource = (typeof APPLICATION_RESOURCES)[number]

export interface Workload {
  gvr: GVR
  kind: string
  row: Row
}

export interface AppGroup {
  /** Stable identity: the label value (plus namespace when split), or the unlabelled bucket. */
  key: string
  /** Display name: the label value, or OTHER_APP for the unlabelled bucket. */
  name: string
  /** Set when one application name spans namespaces and this group is one of them. */
  namespace?: string
  /** True for the bucket of workloads without any application label. */
  unlabelled: boolean
  health: Health
  workloads: Workload[]
}

/** Display name of the bucket of workloads without any application label. */
export const OTHER_APP = 'Other'

/** Application label keys, by precedence. */
const APP_LABELS = ['app.kubernetes.io/part-of', 'app.kubernetes.io/name', 'app'] as const

const KIND: Record<AppResource, string> = {
  deployments: 'Deployment',
  statefulsets: 'StatefulSet',
  daemonsets: 'DaemonSet',
}

/** appName is the application a workload belongs to, or null if unlabelled. */
export function appName(labels: Record<string, string> | null): string | null {
  for (const k of APP_LABELS) {
    const v = labels?.[k]
    if (v) return v
  }
  return null
}

/**
 * rollUp: error if any child is error, else warn if any is warn or still
 * pending (rolling out, not yet available), else ok.
 */
export function rollUp(statuses: string[]): Health {
  if (statuses.includes('error')) return 'error'
  if (statuses.includes('warn') || statuses.includes('pending')) return 'warn'
  return 'ok'
}

/** workloadsOf lists one kind's rows; a kind that failed to list contributes none. */
export function workloadsOf(resource: AppResource, state: RowState, error: SparError | null): Workload[] {
  if (error) return []
  const gvr = { group: 'apps', version: 'v1', resource }
  return [...state.byKey.values()].map((row) => ({ gvr, kind: KIND[resource], row }))
}

/**
 * groupApplications groups workloads by application label, alphabetically
 * (shared collator), with the unlabelled bucket last. An application name
 * found in several namespaces becomes one group per namespace, named with
 * its namespace. Within a group, workloads keep kind order (Deployments,
 * StatefulSets, DaemonSets), then namespace and name.
 *
 * Pass the previous result as `prev`: a group whose members are the same
 * rows (by identity) is returned as the same object, so memoised group
 * components skip re-rendering when a delta touched another group.
 */
export function groupApplications(workloads: Workload[], prev: AppGroup[] = []): AppGroup[] {
  const byName = new Map<string, Workload[]>()
  const unlabelled: Workload[] = []
  for (const wl of workloads) {
    const name = appName(wl.row.labels)
    if (name === null) {
      unlabelled.push(wl)
      continue
    }
    const list = byName.get(name)
    if (list) list.push(wl)
    else byName.set(name, [wl])
  }

  const raw: { key: string; name: string; namespace?: string; unlabelled: boolean; workloads: Workload[] }[] = []
  for (const name of [...byName.keys()].sort(compareText)) {
    const list = byName.get(name)!
    const namespaces = new Set(list.map((wl) => wl.row.namespace))
    if (namespaces.size <= 1) {
      raw.push({ key: `app:${name}`, name, unlabelled: false, workloads: list })
      continue
    }
    for (const ns of [...namespaces].sort(compareText)) {
      raw.push({
        key: `app:${name}\u0000${ns}`,
        name,
        namespace: ns,
        unlabelled: false,
        workloads: list.filter((wl) => wl.row.namespace === ns),
      })
    }
  }
  if (unlabelled.length) raw.push({ key: UNLABELLED_KEY, name: OTHER_APP, unlabelled: true, workloads: unlabelled })

  const before = new Map(prev.map((g) => [g.key, g]))
  return raw.map((g) => {
    const list = g.workloads.sort(byKindThenName)
    const old = before.get(g.key)
    if (old && sameMembers(old.workloads, list)) return old
    return { ...g, health: rollUp(list.map((wl) => wl.row.status)), workloads: list }
  })
}

/**
 * createGrouper returns an incremental groupApplications: each call reuses
 * the groups of the previous call when their members are unchanged.
 */
export function createGrouper(): (workloads: Workload[]) => AppGroup[] {
  let prev: AppGroup[] = []
  return (workloads) => (prev = groupApplications(workloads, prev))
}

/** Key of the bucket for workloads without an application label. */
const UNLABELLED_KEY = '\u0000unlabelled'

const kindRank = (wl: Workload) => APPLICATION_RESOURCES.indexOf(wl.gvr.resource as AppResource)

function byKindThenName(a: Workload, b: Workload): number {
  return (
    kindRank(a) - kindRank(b) || compareText(a.row.namespace, b.row.namespace) || compareText(a.row.name, b.row.name)
  )
}

function sameMembers(a: Workload[], b: Workload[]): boolean {
  return a.length === b.length && a.every((wl, i) => wl.row === b[i].row && wl.gvr.resource === b[i].gvr.resource)
}
