import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createElement } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import type { ObjectRef, Query, Row } from '@/transport/types'
import { overviewFor } from './registry'

const ref = (group: string, resource: string, name: string, namespace = 'ml'): ObjectRef => ({
  cluster: 'c1',
  gvr: { group, version: 'v1', resource },
  namespace,
  name,
})

function podRow(name: string, status = 'ok'): Row {
  return {
    key: `c1/ml/${name}`,
    uid: name,
    cluster: 'c1',
    namespace: 'ml',
    name,
    resourceVersion: '1',
    cells: [],
    status,
    createdAt: '',
    labels: {},
  }
}

/** Renders the registered overview for `objRef` with a live pods subscription. */
async function show(objRef: ObjectRef, object: Record<string, unknown>, pods: Row[] = [], handlers: MemoryHandlers = {}) {
  const onSelect = vi.fn()
  const subs: Query[] = []
  const Comp = overviewFor(objRef)
  expect(Comp, `${objRef.gvr.group}/${objRef.gvr.resource} has a renderer`).toBeDefined()
  const r = await renderWithSpar(createElement(Comp!, { paneId: 'pane-1', objRef, object, onSelect }), {
    Subscribe: async (q) => {
      subs.push(q)
      setTimeout(() => r.t.emit({ type: 'snapshot', subId: 'sub-pods', columns: [], rows: pods }))
      return 'sub-pods'
    },
    Unsubscribe: async () => {},
    ...handlers,
  })
  return { onSelect, subs, t: r.t }
}

describe('workload overviews', () => {
  it('a Deployment shows replicas, rollout, strategy, selector, its live pods and the template', async () => {
    const { onSelect, subs } = await show(
      ref('apps', 'deployments', 'api'),
      {
        kind: 'Deployment',
        metadata: { name: 'api', namespace: 'ml', annotations: { 'deployment.kubernetes.io/revision': '7' } },
        spec: {
          replicas: 3,
          selector: { matchLabels: { app: 'api' } },
          strategy: { type: 'RollingUpdate', rollingUpdate: { maxSurge: 1, maxUnavailable: 0 } },
          template: { spec: { containers: [{ name: 'app', image: 'registry/api:1.4', ports: [{ containerPort: 8080 }] }] } },
        },
        status: { readyReplicas: 2, updatedReplicas: 3, availableReplicas: 2, unavailableReplicas: 1 },
      },
      [podRow('api-1'), podRow('api-2', 'error')],
    )
    expect(screen.getByRole('progressbar', { name: 'Replicas ready' })).toHaveAttribute('aria-valuenow', '2')
    expect(screen.getByText('2/3')).toBeInTheDocument()
    expect(screen.getByText('Rolling out')).toBeInTheDocument()
    expect(screen.getByText('1 unavailable')).toBeInTheDocument()
    expect(screen.getByText(/RollingUpdate \(max surge 1, max unavailable 0\)/)).toBeInTheDocument()
    expect(screen.getByText('7')).toBeInTheDocument() // revision
    expect(screen.getByText('app=api')).toBeInTheDocument()
    // Template containers render like a pod's, without Logs/Shell.
    const tpl = screen.getByRole('region', { name: 'Pod Template' })
    expect(within(tpl).getByText('registry/api:1.4')).toBeInTheDocument()
    expect(within(tpl).queryByRole('button', { name: /^Logs/ })).toBeNull()
    // Live pods by selector, each selecting the Pod.
    expect(subs[0]).toMatchObject({ labelSelector: 'app=api', namespaces: ['ml'], gvr: { resource: 'pods' } })
    await userEvent.click(await screen.findByRole('button', { name: 'api-2' }))
    expect(onSelect).toHaveBeenCalledWith({ cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'pods' }, namespace: 'ml', name: 'api-2' })
  })

  it('a StatefulSet lists its service and volume claim templates', async () => {
    await show(ref('apps', 'statefulsets', 'db'), {
      kind: 'StatefulSet',
      metadata: { name: 'db' },
      spec: {
        replicas: 2,
        serviceName: 'db-headless',
        selector: { matchLabels: { app: 'db' } },
        volumeClaimTemplates: [{ metadata: { name: 'data' }, spec: { storageClassName: 'gp3', resources: { requests: { storage: '20Gi' } } } }],
        template: { spec: { containers: [{ name: 'pg', image: 'postgres:17' }] } },
      },
      status: { readyReplicas: 2, updatedReplicas: 2 },
    })
    expect(screen.getByText('Up to date', { selector: 'span' })).toBeInTheDocument()
    expect(screen.getByText('db-headless')).toBeInTheDocument()
    const claims = screen.getByRole('region', { name: 'Volume Claim Templates' })
    expect(within(claims).getByText('20Gi')).toBeInTheDocument()
    expect(within(claims).getByText('class gp3')).toBeInTheDocument()
  })

  it('a failed Job says why', async () => {
    await show(ref('batch', 'jobs', 'migrate'), {
      kind: 'Job',
      metadata: { name: 'migrate' },
      spec: { completions: 1, backoffLimit: 3, template: { spec: { containers: [{ name: 'm', image: 'tool' }] } } },
      status: {
        failed: 4,
        conditions: [{ type: 'Failed', status: 'True', reason: 'BackoffLimitExceeded', message: 'Job has reached the specified backoff limit' }],
      },
    })
    const summary = screen.getByTestId('overview-summary')
    expect(within(summary).getByText('Failed', { selector: 'span[title]' })).toHaveAttribute(
      'title',
      'Job has reached the specified backoff limit',
    )
    expect(within(screen.getByRole('group', { name: 'Failed' })).getByText('4')).toBeInTheDocument()
  })

  it('a CronJob shows schedule, concurrency and active jobs as links', async () => {
    const { onSelect } = await show(ref('batch', 'cronjobs', 'nightly'), {
      kind: 'CronJob',
      metadata: { name: 'nightly' },
      spec: {
        schedule: '0 2 * * *',
        timeZone: 'Asia/Kolkata',
        concurrencyPolicy: 'Forbid',
        jobTemplate: { spec: { template: { spec: { containers: [{ name: 'b', image: 'backup' }] } } } },
      },
      status: { active: [{ name: 'nightly-29001', namespace: 'ml' }], lastScheduleTime: '2026-12-05T20:30:00Z' },
    })
    expect(screen.getAllByText('0 2 * * *').length).toBeGreaterThan(0)
    expect(screen.getByText('Forbid')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'nightly-29001' }))
    expect(onSelect).toHaveBeenCalledWith({ cluster: 'c1', gvr: { group: 'batch', version: 'v1', resource: 'jobs' }, namespace: 'ml', name: 'nightly-29001' })
  })
})

describe('network overviews', () => {
  it('a Service maps ports to target ports and shows a pending load balancer', async () => {
    await show(ref('', 'services', 'web'), {
      kind: 'Service',
      metadata: { name: 'web' },
      spec: { type: 'LoadBalancer', clusterIP: '10.0.0.7', selector: { app: 'web' }, ports: [{ name: 'http', port: 80, targetPort: 8080, nodePort: 31080 }] },
      status: { loadBalancer: {} },
    })
    expect(screen.getByText('LoadBalancer')).toBeInTheDocument()
    expect(screen.getByText('Address pending')).toBeInTheDocument()
    const ports = screen.getByRole('list', { name: 'Ports' })
    expect(within(ports).getByText('80/TCP')).toBeInTheDocument()
    expect(within(ports).getByText('8080')).toBeInTheDocument()
    expect(within(ports).getByText('(node port 31080)')).toBeInTheDocument()
  })

  it('an Ingress lists host + path → backend with service links and TLS', async () => {
    const { onSelect } = await show(ref('networking.k8s.io', 'ingresses', 'site'), {
      kind: 'Ingress',
      metadata: { name: 'site' },
      spec: {
        ingressClassName: 'nginx',
        tls: [{ hosts: ['shop.example.com'], secretName: 'shop-tls' }],
        rules: [
          { host: 'shop.example.com', http: { paths: [{ path: '/api', pathType: 'Prefix', backend: { service: { name: 'api', port: { number: 8080 } } } }] } },
        ],
      },
      status: { loadBalancer: { ingress: [{ hostname: 'lb.example.net' }] } },
    })
    expect(screen.getByText('nginx')).toBeInTheDocument()
    expect(screen.getByText('lb.example.net')).toBeInTheDocument()
    expect(screen.getByText('secret shop-tls')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'api:8080' }))
    expect(onSelect).toHaveBeenCalledWith({ cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'services' }, namespace: 'ml', name: 'api' })
  })
})

describe('config, storage and cluster overviews', () => {
  it('a ConfigMap shows its values', async () => {
    await show(ref('', 'configmaps', 'cfg'), { kind: 'ConfigMap', metadata: { name: 'cfg' }, data: { LOG_LEVEL: 'debug' } })
    expect(screen.getByText('LOG_LEVEL')).toBeInTheDocument()
    expect(screen.getByText('debug')).toBeInTheDocument()
  })

  it('a Secret shows type, key names and immutable from a masked Get, never values', async () => {
    // The live object is metadata only, as the informer sends it.
    const objRef = ref('', 'secrets', 'db')
    const { t } = await show(objRef, { kind: 'Secret', metadata: { name: 'db', resourceVersion: '3' } }, [], {
      Get: async () => ({
        ref: objRef,
        yaml: 'kind: Secret\ntype: kubernetes.io/tls\nimmutable: true\ndata:\n  tls.crt: "***"\n  tls.key: "***"\n',
        resourceVersion: '3',
        kind: 'Secret',
      }),
    })
    expect(await screen.findByText('kubernetes.io/tls')).toBeInTheDocument()
    expect(screen.getByText('tls.crt')).toBeInTheDocument()
    expect(screen.getByText('tls.key')).toBeInTheDocument()
    expect(screen.getByText('Immutable')).toBeInTheDocument()
    expect(screen.queryByText('***')).toBeNull()
    expect(screen.queryByText('No keys')).toBeNull()
    expect(t.calls.filter((c) => c[0] === 'Get')).toEqual([['Get', objRef, { revealSecret: false }]])
  })

  it('a Secret whose Get fails says so instead of claiming it is empty', async () => {
    await show(ref('', 'secrets', 'db'), { kind: 'Secret', metadata: { name: 'db' } }, [], {
      Get: async () => {
        throw JSON.stringify({ code: 'forbidden', message: 'secrets "db" is forbidden' })
      },
    })
    expect(await screen.findByRole('alert')).toHaveTextContent('secrets "db" is forbidden')
    expect(screen.queryByText('No keys')).toBeNull()
    expect(screen.queryByText('Opaque')).toBeNull()
  })

  it('a PVC shows phase, capacity and links its volume', async () => {
    const { onSelect } = await show(ref('', 'persistentvolumeclaims', 'data'), {
      kind: 'PersistentVolumeClaim',
      metadata: { name: 'data' },
      spec: { storageClassName: 'gp3', volumeName: 'pv-123', resources: { requests: { storage: '20Gi' } }, accessModes: ['ReadWriteOnce'] },
      status: { phase: 'Bound', capacity: { storage: '20Gi' } },
    })
    expect(screen.getByText('Bound')).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'pv-123' }))
    expect(onSelect).toHaveBeenCalledWith({ cluster: 'c1', gvr: { group: '', version: 'v1', resource: 'persistentvolumes' }, namespace: '', name: 'pv-123' })
  })

  it('a Node shows readiness, cordon, pressure, role, GPUs, taints and system info', async () => {
    await show(ref('', 'nodes', 'gpu-1', ''), {
      kind: 'Node',
      metadata: { name: 'gpu-1', labels: { 'node-role.kubernetes.io/worker': '', 'topology.kubernetes.io/zone': 'ap-south-1a' } },
      spec: { unschedulable: true, taints: [{ key: 'nvidia.com/gpu', value: 'present', effect: 'NoSchedule' }] },
      status: {
        conditions: [
          { type: 'Ready', status: 'True' },
          { type: 'DiskPressure', status: 'True', message: 'disk 92% full' },
        ],
        nodeInfo: { kubeletVersion: 'v1.37.0', osImage: 'Ubuntu 24.04', architecture: 'amd64' },
        allocatable: { 'nvidia.com/gpu': '8' },
      },
    })
    const summary = screen.getByTestId('overview-summary')
    for (const t of ['Ready', 'Cordoned', 'DiskPressure', 'worker']) expect(within(summary).getByText(t)).toBeInTheDocument()
    expect(within(screen.getByRole('group', { name: 'GPUs' })).getByText('8')).toBeInTheDocument()
    expect(screen.getByText('nvidia.com/gpu=present:NoSchedule')).toBeInTheDocument()
    expect(screen.getByText('ap-south-1a')).toBeInTheDocument()
    expect(screen.getByText('v1.37.0')).toBeInTheDocument()
  })
})
