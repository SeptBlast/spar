import type { ClusterProvider } from '@/transport/types'

/** Default width (characters) beyond which tree labels are middle-truncated. */
export const MAX_LABEL = 40

const EKS_ARN = /^(arn:[^:]+:eks:[^:]*):[^:]*:(cluster\/.+)$/

/**
 * middleTruncate shortens a context name for the tree (spec §6.3). An EKS
 * ARN drops its account ID (`arn:aws:eks:ap-south-1:…/cluster/prod-uat`);
 * any other name longer than `max` keeps its head and tail around an
 * ellipsis. The caller shows the full name on hover.
 */
export function middleTruncate(name: string, max = MAX_LABEL): string {
  const arn = EKS_ARN.exec(name)
  if (arn) return `${arn[1]}:…/${arn[2]}`
  if (name.length <= max) return name
  const keep = max - 1
  const head = Math.ceil(keep / 2)
  return `${name.slice(0, head)}…${name.slice(name.length - (keep - head))}`
}

/** sourceLabel is the basename of a kubeconfig file or folder source. */
export function sourceLabel(source: string): string {
  const parts = source.split(/[\\/]+/).filter(Boolean)
  return parts.at(-1) ?? 'kubeconfig'
}

/** Display label per provider; also matched by the tree's search box. */
export const PROVIDER_LABEL: Record<ClusterProvider, string> = {
  eks: 'EKS',
  gke: 'GKE',
  aks: 'AKS',
  generic: 'Kubernetes',
}

/**
 * reorder moves `from` to the position `to` holds in `visible`, then
 * appends the entries of `all` that are not visible (pinned clusters that no
 * longer exist) so they stay persisted.
 */
export function reorder(all: string[], visible: string[], from: string, to: string): string[] {
  const next = visible.filter((id) => id !== from)
  next.splice(visible.indexOf(to), 0, from)
  const shown = new Set(visible)
  return [...next, ...all.filter((id) => !shown.has(id))]
}
