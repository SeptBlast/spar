import type { MultiSource } from '@/features/dock/dockStore'
import type { GVR, ObjectRef } from '@/transport/types'

/** Kinds whose pods' logs open together, keyed "group/resource". */
const MULTI_LOG_KINDS = new Set([
  'apps/deployments',
  'apps/statefulsets',
  'apps/daemonsets',
  'apps/replicasets',
  'batch/jobs',
  '/services',
])

export const MULTI_LOGS_LABEL = 'Logs (all pods)'

export const hasMultiLogs = (gvr: GVR) => MULTI_LOG_KINDS.has(`${gvr.group}/${gvr.resource}`)
export const isPods = (gvr: GVR) => gvr.group === '' && gvr.resource === 'pods'
export const isNodes = (gvr: GVR) => gvr.group === '' && gvr.resource === 'nodes'

/** The log source of a workload or Service. */
export const workloadSource = (ref: ObjectRef): MultiSource => ({ resource: ref.gvr.resource, name: ref.name, selector: '' })
