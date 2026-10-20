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
  name: string
  health: Health
  workloads: Workload[]
}

/** The group of workloads without any application label. */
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

/** rollUp: error if any child is error, else warn if any is warn, else ok. */
export function rollUp(statuses: string[]): Health {
  if (statuses.includes('error')) return 'error'
  if (statuses.includes('warn')) return 'warn'
  return 'ok'
}

/** workloadsOf lists one kind's rows; a kind that failed to list contributes none. */
export function workloadsOf(resource: AppResource, state: RowState, error: SparError | null): Workload[] {
  if (error) return []
  const gvr = { group: 'apps', version: 'v1', resource }
  return [...state.byKey.values()].map((row) => ({ gvr, kind: KIND[resource], row }))
}

/**
 * groupApplications groups workloads by application, alphabetically, with
 * Other last. Within a group, workloads keep kind order (Deployments,
 * StatefulSets, DaemonSets), then namespace and name.
 */
export function groupApplications(workloads: Workload[]): AppGroup[] {
  const by = new Map<string, Workload[]>()
  for (const wl of workloads) {
    const name = appName(wl.row.labels) ?? OTHER_APP
    const list = by.get(name) ?? []
    list.push(wl)
    by.set(name, list)
  }
  const kindRank = (wl: Workload) => APPLICATION_RESOURCES.indexOf(wl.gvr.resource as AppResource)
  const names = [...by.keys()].sort((a, b) => (a === OTHER_APP ? 1 : b === OTHER_APP ? -1 : a.localeCompare(b)))
  return names.map((name) => {
    const list = by
      .get(name)!
      .slice()
      .sort(
        (a, b) =>
          kindRank(a) - kindRank(b) ||
          a.row.namespace.localeCompare(b.row.namespace) ||
          a.row.name.localeCompare(b.row.name),
      )
    return { name, health: rollUp(list.map((wl) => wl.row.status)), workloads: list }
  })
}
