import {
  ArrowDownToLine,
  Ban,
  Cable,
  CircleCheck,
  CirclePause,
  CirclePlay,
  GitPullRequestArrow,
  Pause,
  Play,
  RefreshCcwDot,
  RefreshCw,
  RotateCw,
  Scaling,
  Undo2,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import { ARGO_GROUP, FLUX_RESOURCES } from '@/features/gitops/kinds'
import type { GVR } from '@/transport/types'

/** The workload, node, port-forward and GitOps actions (spec §5.5, §6.8). */
export type WorkloadAction =
  | 'scale'
  | 'restart'
  | 'pause'
  | 'resume'
  | 'undo'
  | 'trigger'
  | 'suspend'
  | 'unsuspend'
  | 'cordon'
  | 'uncordon'
  | 'drain'
  | 'forward'
  | 'argo-sync'
  | 'argo-refresh'
  | 'argo-hard-refresh'
  | 'flux-reconcile'
  | 'flux-reset'
  | 'flux-suspend'
  | 'flux-resume'

export const WORKLOAD_ACTIONS: Record<WorkloadAction, { label: string; icon: LucideIcon; bulk?: boolean }> = {
  scale: { label: 'Scale…', icon: Scaling },
  restart: { label: 'Restart', icon: RotateCw, bulk: true },
  pause: { label: 'Pause rollout', icon: Pause },
  resume: { label: 'Resume rollout', icon: Play },
  undo: { label: 'Undo rollout…', icon: Undo2 },
  trigger: { label: 'Trigger now', icon: Zap },
  suspend: { label: 'Suspend', icon: CirclePause, bulk: true },
  unsuspend: { label: 'Resume', icon: CirclePlay, bulk: true },
  cordon: { label: 'Cordon', icon: Ban, bulk: true },
  uncordon: { label: 'Uncordon', icon: CircleCheck, bulk: true },
  drain: { label: 'Drain…', icon: ArrowDownToLine },
  forward: { label: 'Port forward…', icon: Cable },
  'argo-sync': { label: 'Sync…', icon: GitPullRequestArrow },
  'argo-refresh': { label: 'Refresh', icon: RefreshCw, bulk: true },
  'argo-hard-refresh': { label: 'Hard refresh', icon: RefreshCcwDot },
  'flux-reconcile': { label: 'Reconcile now', icon: RefreshCw, bulk: true },
  'flux-reset': { label: 'Reconcile and reset retries', icon: RotateCw },
  'flux-suspend': { label: 'Suspend reconciliation', icon: CirclePause, bulk: true },
  'flux-resume': { label: 'Resume reconciliation', icon: CirclePlay, bulk: true },
}

/** Keyed "group/resource". */
const APPLICABLE: Record<string, WorkloadAction[]> = {
  'apps/deployments': ['scale', 'restart', 'pause', 'resume', 'undo'],
  'apps/statefulsets': ['scale', 'restart', 'undo'],
  'apps/daemonsets': ['restart', 'undo'],
  'apps/replicasets': ['scale'],
  'batch/cronjobs': ['trigger', 'suspend', 'unsuspend'],
  '/nodes': ['cordon', 'uncordon', 'drain'],
  '/pods': ['forward'],
  '/services': ['forward'],
}

APPLICABLE[`${ARGO_GROUP}/applications`] = ['argo-sync', 'argo-refresh', 'argo-hard-refresh']
for (const r of FLUX_RESOURCES) APPLICABLE[`${r.group}/${r.resource}`] = ['flux-reconcile', 'flux-suspend', 'flux-resume']
APPLICABLE['helm.toolkit.fluxcd.io/helmreleases'] = ['flux-reconcile', 'flux-reset', 'flux-suspend', 'flux-resume']

const NONE: WorkloadAction[] = []

/** actionsFor lists the actions a resource type supports. */
export function actionsFor(gvr: GVR): WorkloadAction[] {
  return APPLICABLE[`${gvr.group}/${gvr.resource}`] ?? NONE
}
