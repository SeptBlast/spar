import type { ClusterState } from '@/transport/types'

/** Health-dot classes per cluster state (spec §6, Task 18). */
export const HEALTH_DOT_CLASS: Record<ClusterState, string> = {
  ready: 'bg-status-ok',
  connecting: 'bg-status-pending animate-pulse',
  degraded: 'bg-status-warn',
  unreachable: 'bg-status-error',
  auth_expired: 'bg-status-error',
  disconnected: 'bg-status-idle',
}

export const STATE_LABEL: Record<ClusterState, string> = {
  ready: 'Ready',
  connecting: 'Connecting',
  degraded: 'Degraded',
  unreachable: 'Unreachable',
  auth_expired: 'Auth expired',
  disconnected: 'Disconnected',
}

/**
 * shortName trims long context names for display: the last `/` segment of
 * EKS ARNs (`arn:aws:eks:…:cluster/prod` → `prod`).
 */
export function shortName(name: string): string {
  const slash = name.lastIndexOf('/')
  return slash >= 0 && slash < name.length - 1 ? name.slice(slash + 1) : name
}
