import { usePanes } from '@/state/panes'
import type { GVR, ResourceType } from '@/transport/types'

export const PODS_GVR: GVR = { group: '', version: 'v1', resource: 'pods' }

/** A link target kind: its served GVR and scope. */
export interface KindTarget {
  gvr: GVR
  namespaced: boolean
}

/** Well-known kinds used when the cluster's discovery is not at hand. */
const BUILTIN: Record<string, KindTarget> = {
  '/Node': { gvr: { group: '', version: 'v1', resource: 'nodes' }, namespaced: false },
  '/ServiceAccount': { gvr: { group: '', version: 'v1', resource: 'serviceaccounts' }, namespaced: true },
  '/PersistentVolumeClaim': { gvr: { group: '', version: 'v1', resource: 'persistentvolumeclaims' }, namespaced: true },
  '/ConfigMap': { gvr: { group: '', version: 'v1', resource: 'configmaps' }, namespaced: true },
  '/Secret': { gvr: { group: '', version: 'v1', resource: 'secrets' }, namespaced: true },
  'apps/ReplicaSet': { gvr: { group: 'apps', version: 'v1', resource: 'replicasets' }, namespaced: true },
  'apps/Deployment': { gvr: { group: 'apps', version: 'v1', resource: 'deployments' }, namespaced: true },
  'apps/StatefulSet': { gvr: { group: 'apps', version: 'v1', resource: 'statefulsets' }, namespaced: true },
  'apps/DaemonSet': { gvr: { group: 'apps', version: 'v1', resource: 'daemonsets' }, namespaced: true },
  'batch/Job': { gvr: { group: 'batch', version: 'v1', resource: 'jobs' }, namespaced: true },
  'batch/CronJob': { gvr: { group: 'batch', version: 'v1', resource: 'cronjobs' }, namespaced: true },
}

function groupOf(apiVersion: string): string {
  const i = apiVersion.indexOf('/')
  return i < 0 ? '' : apiVersion.slice(0, i)
}

/**
 * kindTarget resolves a kind (by apiVersion's group) against the cluster's
 * discovery, or against the well-known kinds while discovery is unknown
 * (`types` undefined). Null when the cluster does not serve it.
 */
export function kindTarget(types: ResourceType[] | null | undefined, apiVersion: string, kind: string): KindTarget | null {
  const group = groupOf(apiVersion)
  if (!types) return BUILTIN[`${group}/${kind}`] ?? null
  const t = types.find((x) => x.kind === kind && x.gvr.group === group)
  return t ? { gvr: t.gvr, namespaced: t.namespaced } : null
}

/** openNamespace shows the Pods of one namespace in the pane, with back history. */
export function openNamespace(paneId: string, namespace: string) {
  usePanes.getState().navigate(paneId, { view: 'resources', gvr: PODS_GVR, namespaces: [namespace], selection: null })
}

/**
 * openObject shows `target`'s table in the pane (same cluster) and selects
 * the object, with back history. The text filters belong to the previous
 * type and are cleared, and a namespace filter that excludes the target is
 * lifted, so the target row is not filtered out.
 */
export function openObject(paneId: string, cluster: string, target: KindTarget, namespace: string, name: string) {
  const shown = usePanes.getState().panes.find((p) => p.id === paneId)?.namespaces
  const hidden = target.namespaced && !!shown?.length && !shown.includes(namespace)
  usePanes.getState().navigate(paneId, {
    ...(hidden && { namespaces: [] }),
    view: 'resources',
    gvr: target.gvr,
    search: '',
    labelSelector: '',
    selection: { cluster, gvr: target.gvr, namespace: target.namespaced ? namespace : '', name },
  })
}
