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

const EKS_PARTS = /^arn:[^:]+:eks:([^:]*):([^:]*):cluster\/(.+)$/
const GKE_PARTS = /^gke_([^_]+)_([^_]+)_(.+)$/
const AKS_REGION = /\.hcp\.([a-z0-9-]+)\.azmk8s\.io/

/**
 * friendlyName is how the catalog shows a context: the cluster's own name
 * as the title and where it lives as the subtitle. EKS ARNs and GKE
 * `gke_<project>_<location>_<name>` contexts are split into name, region or
 * zone, and account or project; AKS takes its region from the API server
 * host; other clusters show the server host. The full context name stays
 * the hover text.
 */
export function friendlyName(info: { name: string; server: string; provider: ClusterProvider }): { title: string; subtitle: string } {
  const eks = EKS_PARTS.exec(info.name)
  if (eks) return { title: eks[3], subtitle: [eks[1], eks[2]].filter(Boolean).join(' · ') }
  const gke = GKE_PARTS.exec(info.name)
  if (gke) return { title: gke[3], subtitle: `${gke[2]} · ${gke[1]}` }
  let host = ''
  try {
    host = info.server ? new URL(info.server).host : ''
  } catch {
    host = info.server
  }
  const aks = AKS_REGION.exec(host)
  if (info.provider === 'aks' && aks) return { title: info.name, subtitle: aks[1] }
  return { title: info.name, subtitle: host }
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
