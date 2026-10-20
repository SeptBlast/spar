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

/** Two-character rail monogram. */
export function monogram(name: string): string {
  const words = shortName(name)
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
  if (words.length === 0) return '?'
  if (words.length === 1) return words[0].slice(0, 2).toUpperCase()
  return (words[0][0] + words[1][0]).toUpperCase()
}
