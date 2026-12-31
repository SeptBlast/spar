import { describe, expect, it } from 'vitest'
import type { ResourceType } from '@/transport/types'

const GATEWAY = 'gateway.networking.k8s.io'
import { buildNav, findNode, type NavNode } from './navModel'

function rt(group: string, resource: string, kind: string, category = 'Other', version = 'v1'): ResourceType {
  return {
    gvr: { group, version, resource },
    kind,
    namespaced: true,
    verbs: ['list', 'watch'],
    category,
    columns: [],
  }
}

/** A typical cluster's discovery, deliberately out of order. */
const CORE: ResourceType[] = [
  rt('', 'events', 'Event', 'Cluster'),
  rt('events.k8s.io', 'events', 'Event', 'Cluster'),
  rt('rbac.authorization.k8s.io', 'roles', 'Role', 'Access Control'),
  rt('', 'namespaces', 'Namespace', 'Cluster'),
  rt('', 'services', 'Service', 'Network'),
  rt('apps', 'statefulsets', 'StatefulSet', 'Workloads'),
  rt('', 'pods', 'Pod', 'Workloads'),
  rt('', 'configmaps', 'ConfigMap', 'Config'),
  rt('apps', 'deployments', 'Deployment', 'Workloads'),
  rt('', 'nodes', 'Node', 'Cluster'),
  rt('', 'persistentvolumeclaims', 'PersistentVolumeClaim', 'Storage'),
  rt('apiregistration.k8s.io', 'apiservices', 'APIService', 'Cluster'),
]

const labels = (nodes: NavNode[]) => nodes.map((n) => n.label)
const children = (nodes: NavNode[], id: string) => {
  const n = findNode(nodes, id)
  return n?.kind === 'folder' ? n.children : []
}

describe('buildNav', () => {
  it('buildNav hides absent APIs and keeps spec order', () => {
    const nav = buildNav(CORE)
    expect(labels(nav)).toEqual([
      'Overview',
      'Applications',
      'Nodes',
      'Workloads',
      'Config',
      'Network',
      'Storage',
      'Namespaces',
      'Events',
      'Access Control',
    'Security',
      'Cost',
    ])
    // Spec order inside a folder, absent kinds (DaemonSets, Jobs, …) hidden.
    expect(labels(children(nav, 'workloads'))).toEqual(['Pods', 'Deployments', 'StatefulSets'])
    // Events prefers the core group when both are served.
    const events = findNode(nav, 'events')
    expect(events?.kind === 'type' && events.type.gvr.group).toBe('')
    // A cluster without apps has no Applications, without nodes no Overview/Nodes.
    const bare = buildNav([rt('', 'pods', 'Pod', 'Workloads'), rt('', 'configmaps', 'ConfigMap', 'Config')])
    expect(labels(bare)).toEqual(['Workloads', 'Config', 'Security', 'Cost'])
    // Cost needs no API group.
    expect(labels(buildNav([]))).toEqual(['Cost'])
    // Only the events.k8s.io group: Events still appears.
    const onlyNew = buildNav([rt('events.k8s.io', 'events', 'Event', 'Cluster')])
    expect(labels(onlyNew)).toEqual(['Events', 'Cost'])
  })

  it('Security lists Posture with Pods, and Vulnerabilities only with Trivy reports', () => {
    expect(labels(children(buildNav(CORE), 'security'))).toEqual(['Posture'])
    const trivy: ResourceType = {
      ...CORE[0],
      gvr: { group: 'aquasecurity.github.io', version: 'v1alpha1', resource: 'configauditreports' },
      kind: 'ConfigAuditReport',
      category: 'Custom Resources',
    }
    expect(labels(children(buildNav([...CORE, trivy]), 'security'))).toEqual(['Posture', 'Vulnerabilities'])
    expect(findNode(buildNav(CORE.filter((t) => t.gvr.resource !== 'pods')), 'security')).toBeUndefined()
  })

  it('Helm lists Releases and Charts where Secrets are served', () => {
    expect(findNode(buildNav(CORE.filter((t) => t.gvr.resource !== 'secrets')), 'helm')).toBeUndefined()
    const nav = buildNav([...CORE, rt('', 'secrets', 'Secret', 'Config')])
    expect(labels(children(nav, 'helm'))).toEqual(['Releases', 'Charts'])
  })

  it('Network keeps common kinds directly and groups Ingress and Gateway', () => {
    const nav = buildNav([
      ...CORE,
      rt('networking.k8s.io', 'networkpolicies', 'NetworkPolicy', 'Network'),
      rt('networking.k8s.io', 'ingresses', 'Ingress', 'Network'),
      rt('networking.k8s.io', 'ingressclasses', 'IngressClass', 'Network'),
      rt(GATEWAY, 'gateways', 'Gateway', 'Network'),
    ])
    expect(labels(children(nav, 'network'))).toEqual(['Services', 'NetworkPolicies', 'Ingress', 'Gateway'])
    expect(labels(children(nav, 'network/ingress'))).toEqual(['Ingresses', 'IngressClasses'])
    expect(labels(children(nav, 'network/gateway'))).toEqual(['Gateways'])
    // No Gateway API served: no empty Gateway folder.
    const noGateway = buildNav([...CORE, rt('networking.k8s.io', 'ingresses', 'Ingress', 'Network')])
    expect(labels(children(noGateway, 'network'))).toEqual(['Services', 'Ingress'])
    // No Ingress served: no empty Ingress folder.
    const noIngress = buildNav([...CORE, rt(GATEWAY, 'httproutes', 'HTTPRoute', 'Network')])
    expect(labels(children(noIngress, 'network'))).toEqual(['Services', 'Gateway'])
  })

  it('Device Resources appears only with resource.k8s.io kinds', () => {
    expect(findNode(buildNav(CORE), 'device')).toBeUndefined()
    const nav = buildNav([
      ...CORE,
      rt('resource.k8s.io', 'resourceclaims', 'ResourceClaim', 'Device Resources'),
      rt('resource.k8s.io', 'deviceclasses', 'DeviceClass', 'Device Resources'),
      rt('resource.k8s.io', 'resourceslices', 'ResourceSlice', 'Device Resources'),
    ])
    expect(labels(nav)).toEqual([
      'Overview',
      'Applications',
      'Nodes',
      'Workloads',
      'Config',
      'Network',
      'Storage',
      'Device Resources',
      'Namespaces',
      'Events',
      'Access Control',
    'Security',
      'Cost',
    ])
    // Fixed order, ResourceClaimTemplates absent.
    expect(labels(children(nav, 'device'))).toEqual(['DeviceClasses', 'ResourceSlices', 'ResourceClaims'])
  })

  it('Custom Resources grouped by API group', () => {
    const nav = buildNav([
      ...CORE,
      rt('monitoring.coreos.com', 'servicemonitors', 'ServiceMonitor', 'Custom Resources'),
      rt('cert-manager.io', 'issuers', 'Issuer', 'Custom Resources'),
      rt('monitoring.coreos.com', 'alertmanagers', 'Alertmanager', 'Custom Resources'),
      rt('cert-manager.io', 'certificates', 'Certificate', 'Custom Resources'),
      // Gateway API is Network, not a custom resource group.
      rt('gateway.networking.k8s.io', 'httproutes', 'HTTPRoute', 'Network'),
      rt('gateway.networking.k8s.io', 'gateways', 'Gateway', 'Network'),
    ])
    expect(labels(nav).slice(-2)).toEqual(['Custom Resources', 'Cost'])
    const groups = children(nav, 'custom')
    expect(labels(groups)).toEqual(['cert-manager.io', 'monitoring.coreos.com'])
    expect(labels(children(nav, 'custom/cert-manager.io'))).toEqual(['Certificate', 'Issuer'])
    expect(labels(children(nav, 'custom/monitoring.coreos.com'))).toEqual(['Alertmanager', 'ServiceMonitor'])
    expect(labels(children(nav, 'network'))).toEqual(['Services', 'Gateway'])
    expect(labels(children(nav, 'network/gateway'))).toEqual(['Gateways', 'HTTPRoutes'])
  })

  it('handles a large discovery: ~50 CRD groups, multi-version resources, unknown Gateway API kinds', () => {
    const crds: ResourceType[] = []
    for (let i = 49; i >= 0; i--) {
      const g = `g${String(i).padStart(2, '0')}.example.io`
      crds.push(rt(g, 'things', 'Thing', 'Custom Resources'), rt(g, 'others', 'Other', 'Custom Resources'))
    }
    const nav = buildNav([
      ...CORE,
      ...crds,
      // Same resource at several versions: the first seen (preferred) wins.
      rt('multi.example.io', 'widgets', 'Widget', 'Custom Resources', 'v2'),
      rt('multi.example.io', 'widgets', 'Widget', 'Custom Resources', 'v1beta1'),
      rt('apps', 'deployments', 'Deployment', 'Workloads', 'v1beta2'),
      // Gateway API: an unknown kind follows the known ones.
      rt(GATEWAY, 'xbackendpolicies', 'XBackendPolicy', 'Network'),
      rt(GATEWAY, 'httproutes', 'HTTPRoute', 'Network'),
      rt(GATEWAY, 'gatewayclasses', 'GatewayClass', 'Network'),
    ])
    const groups = children(nav, 'custom')
    expect(groups).toHaveLength(51)
    expect(groups[0].label).toBe('g00.example.io')
    expect(groups.at(-2)?.label).toBe('g49.example.io')
    expect(labels(children(nav, 'custom/g07.example.io'))).toEqual(['Other', 'Thing'])
    const widgets = children(nav, 'custom/multi.example.io')
    expect(widgets).toHaveLength(1)
    expect(widgets[0].kind === 'type' && widgets[0].type.gvr.version).toBe('v2')
    const deploy = findNode(nav, 'workloads/deployments.apps')
    expect(deploy?.kind === 'type' && deploy.type.gvr.version).toBe('v1')
    expect(labels(children(nav, 'network/gateway'))).toEqual(['GatewayClasses', 'HTTPRoutes', 'XBackendPolicy'])
    // Every node ID is unique.
    const ids: string[] = []
    const walk = (ns: NavNode[]) => ns.forEach((n) => (ids.push(n.id), n.kind === 'folder' && walk(n.children)))
    walk(nav)
    expect(new Set(ids).size).toBe(ids.length)
  })
})
