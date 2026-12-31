import { ARGO_RESOURCES, FLUX_RESOURCES, isGitOpsType } from '@/features/gitops/kinds'
import type { GVR, ResourceType } from '@/transport/types'

/**
 * The per-cluster navigation tree (spec §6.4, Phase 1 entries), derived
 * from discovery (ListResourceTypes). Every entry is optional: discovery
 * differs between EKS, AKS, GKE, RKE2 and vanilla clusters, so an entry is
 * shown only when its API is served, and a folder only when it has
 * entries. Cost is always listed.
 */

/** The cluster views a pane can show besides a resource table. */
export type NavView =
  | 'overview'
  | 'applications'
  | 'helm-releases'
  | 'helm-charts'
  | 'gitops-drift'
  | 'security-posture'
  | 'security-vulnerabilities'
  | 'cost'

export type NavNode =
  | { kind: 'view'; id: string; label: string; view: NavView }
  | { kind: 'type'; id: string; label: string; type: ResourceType }
  | { kind: 'folder'; id: string; label: string; children: NavNode[] }

/** One wanted resource: the first served group wins. */
interface Want {
  groups: string[]
  resource: string
  label: string
}

const w = (group: string | string[], resource: string, label: string): Want => ({
  groups: typeof group === 'string' ? [group] : group,
  resource,
  label,
})

const WORKLOADS = [
  w('', 'pods', 'Pods'),
  w('apps', 'deployments', 'Deployments'),
  w('apps', 'daemonsets', 'DaemonSets'),
  w('apps', 'statefulsets', 'StatefulSets'),
  w('apps', 'replicasets', 'ReplicaSets'),
  w('batch', 'jobs', 'Jobs'),
  w('batch', 'cronjobs', 'CronJobs'),
]

const CONFIG = [
  w('', 'configmaps', 'ConfigMaps'),
  w('', 'secrets', 'Secrets'),
  w('', 'resourcequotas', 'ResourceQuotas'),
  w('', 'limitranges', 'LimitRanges'),
  w('autoscaling', 'horizontalpodautoscalers', 'HPAs'),
  w('policy', 'poddisruptionbudgets', 'PDBs'),
  w('scheduling.k8s.io', 'priorityclasses', 'PriorityClasses'),
  w('node.k8s.io', 'runtimeclasses', 'RuntimeClasses'),
  w('coordination.k8s.io', 'leases', 'Leases'),
  w('admissionregistration.k8s.io', 'mutatingwebhookconfigurations', 'Mutating Webhooks'),
  w('admissionregistration.k8s.io', 'validatingwebhookconfigurations', 'Validating Webhooks'),
]

export const GATEWAY_GROUP = 'gateway.networking.k8s.io'

/** Common network kinds, directly under Network. */
const NETWORK = [
  w('', 'services', 'Services'),
  w('', 'endpoints', 'Endpoints'),
  w('discovery.k8s.io', 'endpointslices', 'EndpointSlices'),
  w('networking.k8s.io', 'networkpolicies', 'NetworkPolicies'),
]

/** Network > Ingress. */
const INGRESS = [
  w('networking.k8s.io', 'ingresses', 'Ingresses'),
  w('networking.k8s.io', 'ingressclasses', 'IngressClasses'),
]

/** Gateway API kinds in display order; other kinds of the group follow by kind. */
const GATEWAY = [
  w(GATEWAY_GROUP, 'gatewayclasses', 'GatewayClasses'),
  w(GATEWAY_GROUP, 'gateways', 'Gateways'),
  w(GATEWAY_GROUP, 'httproutes', 'HTTPRoutes'),
  w(GATEWAY_GROUP, 'grpcroutes', 'GRPCRoutes'),
  w(GATEWAY_GROUP, 'tlsroutes', 'TLSRoutes'),
  w(GATEWAY_GROUP, 'tcproutes', 'TCPRoutes'),
  w(GATEWAY_GROUP, 'udproutes', 'UDPRoutes'),
  w(GATEWAY_GROUP, 'referencegrants', 'ReferenceGrants'),
  w(GATEWAY_GROUP, 'backendtlspolicies', 'BackendTLSPolicies'),
]

const STORAGE = [
  w('', 'persistentvolumeclaims', 'PersistentVolumeClaims'),
  w('', 'persistentvolumes', 'PersistentVolumes'),
  w('storage.k8s.io', 'storageclasses', 'StorageClasses'),
  w('storage.k8s.io', 'volumeattachments', 'VolumeAttachments'),
  w('storage.k8s.io', 'csidrivers', 'CSIDrivers'),
  w('storage.k8s.io', 'csinodes', 'CSINodes'),
]

/** Kubernetes Dynamic Resource Allocation (GPU-first). */
export const DRA_GROUP = 'resource.k8s.io'

const DEVICE = [
  w(DRA_GROUP, 'deviceclasses', 'DeviceClasses'),
  w(DRA_GROUP, 'resourceslices', 'ResourceSlices'),
  w(DRA_GROUP, 'resourceclaims', 'ResourceClaims'),
  w(DRA_GROUP, 'resourceclaimtemplates', 'ResourceClaimTemplates'),
]

const ACCESS = [
  w('', 'serviceaccounts', 'ServiceAccounts'),
  w('rbac.authorization.k8s.io', 'roles', 'Roles'),
  w('rbac.authorization.k8s.io', 'rolebindings', 'RoleBindings'),
  w('rbac.authorization.k8s.io', 'clusterroles', 'ClusterRoles'),
  w('rbac.authorization.k8s.io', 'clusterrolebindings', 'ClusterRoleBindings'),
]

const ARGO = ARGO_RESOURCES.map((r) => w(r.group, r.resource, r.label))
const FLUX = FLUX_RESOURCES.map((r) => w(r.group, r.resource, r.label))

const NODES = w('', 'nodes', 'Nodes')
const NAMESPACES = w('', 'namespaces', 'Namespaces')
/** Core events first (the table's columns are built for them), then events.k8s.io. */
const EVENTS = w(['', 'events.k8s.io'], 'events', 'Events')

/** The workload kinds the Applications view groups (apps/v1). */
export const APPLICATION_RESOURCES = ['deployments', 'statefulsets', 'daemonsets'] as const

/** The Trivy Operator's report group and the kinds Security ▸ Vulnerabilities reads. */
const TRIVY_GROUP = 'aquasecurity.github.io'
const TRIVY_REPORTS = ['vulnerabilityreports', 'configauditreports', 'exposedsecretreports', 'rbacassessmentreports']

/** hasTrivyReports: the cluster serves at least one Trivy Operator report. */
export function hasTrivyReports(types: ResourceType[]): boolean {
  return types.some((t) => t.gvr.group === TRIVY_GROUP && TRIVY_REPORTS.includes(t.gvr.resource))
}

/** Groups whose kinds have a home outside Custom Resources. */
const NOT_CUSTOM = new Set([GATEWAY_GROUP, DRA_GROUP])

const typeKey = (group: string, resource: string) => `${group}/${resource}`

/** typeNodeId is the nav ID of a resource type leaf under `parent`. */
const typeNodeId = (parent: string, t: ResourceType) =>
  `${parent}/${t.gvr.group ? `${t.gvr.resource}.${t.gvr.group}` : t.gvr.resource}`

const byKind = (a: ResourceType, b: ResourceType) =>
  a.kind.localeCompare(b.kind) || a.gvr.resource.localeCompare(b.gvr.resource)

/**
 * buildNav turns discovery into the navigation tree. It is pure: same types
 * in, same tree out, in the fixed order of spec §6.4.
 */
export function buildNav(types: ResourceType[]): NavNode[] {
  const index = new Map<string, ResourceType>()
  for (const t of types) {
    const k = typeKey(t.gvr.group, t.gvr.resource)
    if (!index.has(k)) index.set(k, t)
  }
  const find = (want: Want): ResourceType | undefined => {
    for (const g of want.groups) {
      const t = index.get(typeKey(g, want.resource))
      if (t) return t
    }
    return undefined
  }
  const leaf = (id: string, want: Want): NavNode | null => {
    const t = find(want)
    return t ? { kind: 'type', id, label: want.label, type: t } : null
  }
  const leaves = (parent: string, wants: Want[]): NavNode[] =>
    wants.flatMap((want) => {
      const t = find(want)
      return t
        ? [
            {
              kind: 'type' as const,
              id: typeNodeId(parent, t),
              label: want.label,
              type: t,
            },
          ]
        : []
    })
  const folder = (id: string, label: string, children: NavNode[]): NavNode | null =>
    children.length ? { kind: 'folder', id, label, children } : null

  // Gateway API: known kinds in order, then the rest of the group by kind.
  const gatewayKnown = new Set(GATEWAY.map((g) => g.resource))
  const gatewayExtra: NavNode[] = types
    .filter((t) => t.gvr.group === GATEWAY_GROUP && !gatewayKnown.has(t.gvr.resource))
    .sort(byKind)
    .map((t) => ({
      kind: 'type',
      id: typeNodeId('network/gateway', t),
      label: t.kind,
      type: t,
    }))

  // Custom Resources: by API group, then kind, both alphabetical.
  const customByGroup = new Map<string, ResourceType[]>()
  for (const t of index.values()) {
    if (t.category !== 'Custom Resources' || NOT_CUSTOM.has(t.gvr.group) || isGitOpsType(t.gvr)) continue
    const list = customByGroup.get(t.gvr.group) ?? []
    list.push(t)
    customByGroup.set(t.gvr.group, list)
  }
  const customGroups: NavNode[] = [...customByGroup.keys()]
    .sort((a, b) => a.localeCompare(b))
    .map((group) => {
      const id = `custom/${group}`
      const children: NavNode[] = customByGroup
        .get(group)!
        .sort(byKind)
        .map((t) => ({
          kind: 'type',
          id: `${id}/${t.gvr.resource}`,
          label: t.kind,
          type: t,
        }))
      return { kind: 'folder', id, label: group, children }
    })

  const hasApps = APPLICATION_RESOURCES.some((r) => index.has(typeKey('apps', r)))
  const hasNodes = !!find(NODES)

  // GitOps: only what the cluster's CRDs serve, and nothing without them.
  const gitops = [
    folder('gitops/argo', 'Argo CD', leaves('gitops/argo', ARGO)),
    folder('gitops/flux', 'Flux', leaves('gitops/flux', FLUX)),
  ].filter((n): n is NavNode => n !== null)
  if (gitops.length > 0) gitops.unshift({ kind: 'view', id: 'gitops/drift', label: 'Drift', view: 'gitops-drift' })

  const nodes: (NavNode | null)[] = [
    hasNodes ? { kind: 'view', id: 'overview', label: 'Overview', view: 'overview' } : null,
    hasApps
      ? {
          kind: 'view',
          id: 'applications',
          label: 'Applications',
          view: 'applications',
        }
      : null,
    leaf('nodes', NODES),
    folder('workloads', 'Workloads', leaves('workloads', WORKLOADS)),
    folder('config', 'Config', leaves('config', CONFIG)),
    folder(
      'network',
      'Network',
      [
        ...leaves('network', NETWORK),
        folder('network/ingress', 'Ingress', leaves('network/ingress', INGRESS)),
        folder('network/gateway', 'Gateway', [...leaves('network/gateway', GATEWAY), ...gatewayExtra]),
      ].filter((n): n is NavNode => n !== null),
    ),
    folder('storage', 'Storage', leaves('storage', STORAGE)),
    folder('device', 'Device Resources', leaves('device', DEVICE)),
    leaf('namespaces', NAMESPACES),
    leaf('events', EVENTS),
    folder('access', 'Access Control', leaves('access', ACCESS)),
    // Releases are stored in Secrets.
    folder(
      'helm',
      'Helm',
      index.has(typeKey('', 'secrets'))
        ? [
            { kind: 'view', id: 'helm/releases', label: 'Releases', view: 'helm-releases' },
            { kind: 'view', id: 'helm/charts', label: 'Charts', view: 'helm-charts' },
          ]
        : [],
    ),
    folder('gitops', 'GitOps', gitops),
    folder('security', 'Security', [
      ...(index.has(typeKey('', 'pods'))
        ? [{ kind: 'view' as const, id: 'security/posture', label: 'Posture', view: 'security-posture' as const }]
        : []),
      ...(hasTrivyReports(types)
        ? [
            {
              kind: 'view' as const,
              id: 'security/vulnerabilities',
              label: 'Vulnerabilities',
              view: 'security-vulnerabilities' as const,
            },
          ]
        : []),
    ]),
    folder('custom', 'Custom Resources', customGroups),
    // Priced from pod requests: it needs no API group of its own.
    { kind: 'view', id: 'cost', label: 'Cost', view: 'cost' },
  ]
  return nodes.filter((n): n is NavNode => n !== null)
}

/** findNode looks a node up by ID anywhere in the tree. */
export function findNode(nodes: NavNode[], id: string): NavNode | undefined {
  for (const n of nodes) {
    if (n.id === id) return n
    if (n.kind === 'folder') {
      const hit = findNode(n.children, id)
      if (hit) return hit
    }
  }
  return undefined
}

export function sameGVR(a: GVR | null | undefined, b: GVR | null | undefined): boolean {
  return !!a && !!b && a.group === b.group && a.version === b.version && a.resource === b.resource
}
