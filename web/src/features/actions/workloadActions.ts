import {
  ArrowDownToLine,
  Ban,
  CircleCheck,
  CirclePause,
  CirclePlay,
  Pause,
  Play,
  RotateCw,
  Scaling,
  Undo2,
  Zap,
  type LucideIcon,
} from 'lucide-react'
import type { GVR } from '@/transport/types'

/** The workload and node actions (spec §5.5). */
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
}

/** Keyed "group/resource". */
const APPLICABLE: Record<string, WorkloadAction[]> = {
  'apps/deployments': ['scale', 'restart', 'pause', 'resume', 'undo'],
  'apps/statefulsets': ['scale', 'restart', 'undo'],
  'apps/daemonsets': ['restart', 'undo'],
  'apps/replicasets': ['scale'],
  'batch/cronjobs': ['trigger', 'suspend', 'unsuspend'],
  '/nodes': ['cordon', 'uncordon', 'drain'],
}

const NONE: WorkloadAction[] = []

/** actionsFor lists the actions a resource type supports. */
export function actionsFor(gvr: GVR): WorkloadAction[] {
  return APPLICABLE[`${gvr.group}/${gvr.resource}`] ?? NONE
}
