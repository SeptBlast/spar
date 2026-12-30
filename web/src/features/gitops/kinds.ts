import type { ArgoDestination, GVR, ResourceType } from '@/transport/types'

/** The Argo CD and Flux resources Spar has views for (spec §6.8). */
export const ARGO_GROUP = 'argoproj.io'

export const ARGO_RESOURCES = [
  { group: ARGO_GROUP, resource: 'applications', label: 'Applications' },
  { group: ARGO_GROUP, resource: 'applicationsets', label: 'ApplicationSets' },
]

export const FLUX_RESOURCES = [
  { group: 'kustomize.toolkit.fluxcd.io', resource: 'kustomizations', label: 'Kustomizations' },
  { group: 'helm.toolkit.fluxcd.io', resource: 'helmreleases', label: 'HelmReleases' },
  { group: 'source.toolkit.fluxcd.io', resource: 'gitrepositories', label: 'GitRepositories' },
  { group: 'source.toolkit.fluxcd.io', resource: 'ocirepositories', label: 'OCIRepositories' },
  { group: 'source.toolkit.fluxcd.io', resource: 'helmrepositories', label: 'HelmRepositories' },
]

const GITOPS = new Set([...ARGO_RESOURCES, ...FLUX_RESOURCES].map((r) => `${r.group}/${r.resource}`))

export const isGitOpsType = (gvr: Pick<GVR, 'group' | 'resource'>) => GITOPS.has(`${gvr.group}/${gvr.resource}`)

/** servesGitOps reports whether the cluster has any Argo CD or Flux CRD. */
export const servesGitOps = (types: ResourceType[]) => types.some((t) => isGitOpsType(t.gvr))

/**
 * isLocalDestination reports whether an Application deploys into the cluster
 * that holds it: Argo CD's in-cluster name or address, or this context's
 * server.
 */
export function isLocalDestination(d: Partial<ArgoDestination>, server: string | undefined): boolean {
  if (d.server) return d.server === 'https://kubernetes.default.svc' || d.server === server
  return d.name === 'in-cluster'
}
