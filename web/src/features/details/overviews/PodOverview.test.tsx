import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { useActionRequest } from '@/features/actions/actionStore'
import { READ_ONLY_TOOLTIP } from '@/features/actions/useClusterGuards'
import { usePanes } from '@/state/panes'
import { clusterInfo, renderWithSpar } from '@/test/spar'
import type { MemoryHandlers } from '@/transport/memory'
import { SparError } from '@/transport/transport'
import type { ResourceType } from '@/transport/types'
import { ISTIO_POD_REF, istioPod, POD_NAME, POD_NS, STARTUP_CMD } from './fixtures/istioPod'
import { TCP_ONLY_TOOLTIP } from './ContainerSection'
import { PodOverview } from './PodOverview'
import { overviewFor } from './registry'

const RS = { group: 'apps', version: 'v1', resource: 'replicasets' }
const NODES = { group: '', version: 'v1', resource: 'nodes' }
const SAS = { group: '', version: 'v1', resource: 'serviceaccounts' }
const PVCS = { group: '', version: 'v1', resource: 'persistentvolumeclaims' }
const PODS = ISTIO_POD_REF.gvr

const TYPES: ResourceType[] = [
  { gvr: PODS, kind: 'Pod', namespaced: true, verbs: [], category: 'Workloads', columns: [] },
  { gvr: RS, kind: 'ReplicaSet', namespaced: true, verbs: [], category: 'Workloads', columns: [] },
  { gvr: NODES, kind: 'Node', namespaced: false, verbs: [], category: 'Cluster', columns: [] },
  { gvr: SAS, kind: 'ServiceAccount', namespaced: true, verbs: [], category: 'Access Control', columns: [] },
  { gvr: PVCS, kind: 'PersistentVolumeClaim', namespaced: true, verbs: [], category: 'Storage', columns: [] },
]

async function renderPod(handlers: MemoryHandlers = {}, object: Record<string, unknown> | null = istioPod()) {
  const r = await renderWithSpar(
    <PodOverview paneId="pane-1" objRef={ISTIO_POD_REF} object={object} onSelect={() => {}} />,
    {
      ListResourceTypes: async () => TYPES,
      Events: async () => [],
      PodMetrics: async () => ({ [`${POD_NS}/${POD_NAME}`]: { cpu: '250m', memory: '1024Mi' } }),
      PodResources: async () => ({ lines: [] }),
      ...handlers,
    },
  )
  act(() => usePanes.getState().update('pane-1', { cluster: 'c1', gvr: PODS, selection: ISTIO_POD_REF }))
  return r
}

const region = (name: string) => screen.getByRole('region', { name })
const container = (name: string) => screen.getByRole('region', { name: `Container ${name}` })

describe('PodOverview', () => {
  it('is registered for pods', () => {
    expect(overviewFor(ISTIO_POD_REF)).toBe(PodOverview)
    // ReplicaSets have their own (workload) renderer; unknown kinds fall back.
    expect(overviewFor({ ...ISTIO_POD_REF, gvr: RS })).toBeDefined()
    expect(overviewFor({ ...ISTIO_POD_REF, gvr: { group: 'x.io', version: 'v1', resource: 'widgets' } })).toBeUndefined()
  })

  it('PodOverview renders properties, volumes grouped by type, init and main containers', async () => {
    await renderPod()
    // Sections in spec §6.6 order.
    const sections = screen
      .getAllByRole('region')
      .map((r) => r.getAttribute('aria-label'))
      .filter((n) => ['Properties', 'Pod Volumes', 'Init Containers', 'Containers', 'Events'].includes(n ?? ''))
    expect(sections).toEqual(['Properties', 'Pod Volumes', 'Init Containers', 'Containers', 'Events'])

    const props = region('Properties')
    expect(within(props).getByText(POD_NAME)).toBeInTheDocument()
    expect(within(props).getByText(/^\d+d \d+h ago \(12 Oct 2026, \d\d:\d\d:35 GMT/)).toBeInTheDocument()
    expect(within(props).getByText('Burstable')).toBeInTheDocument()
    expect(within(props).getByText('Running')).toBeInTheDocument()
    expect(within(props).getByText('10.42.3.17, fd00:42:3::17')).toBeInTheDocument()

    // Labels and annotations are collapsed with a count; last-applied is never shown.
    const labels = within(props).getByRole('button', { name: '4 Labels' })
    expect(labels).toHaveAttribute('aria-expanded', 'false')
    expect(screen.queryByText('app=inference-api')).toBeNull()
    await userEvent.click(labels)
    expect(screen.getByText('app=inference-api')).toBeInTheDocument()
    await userEvent.click(within(props).getByRole('button', { name: '4 Annotations' }))
    expect(screen.getByText('prometheus.io/scrape=true')).toBeInTheDocument()
    expect(screen.queryByText(/last-applied-configuration/)).toBeNull()

    // Conditions are chips; a False one is greyed.
    expect(within(props).getByText('Ready')).toHaveAttribute('data-status', 'True')
    expect(within(props).getByText('DisruptionTarget')).toHaveAttribute('data-status', 'False')

    // Tolerations and node affinities are collapsed with counts.
    await userEvent.click(within(props).getByRole('button', { name: '3 Tolerations' }))
    expect(screen.getByText('node.kubernetes.io/not-ready Exists :NoExecute for 300s')).toBeInTheDocument()
    await userEvent.click(within(props).getByRole('button', { name: '2 Node Affinities' }))
    expect(screen.getByText('required: nvidia.com/gpu.product In [NVIDIA-A100-SXM4-80GB, NVIDIA-H100-80GB-HBM3]')).toBeInTheDocument()
    expect(screen.getByText('preferred (weight 50): topology.kubernetes.io/zone In [ap-south-1a]')).toBeInTheDocument()

    // Links navigate the pane with history.
    await userEvent.click(within(props).getByRole('link', { name: 'ReplicaSet inference-api-7c9f8d6b5' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: RS, namespace: POD_NS, name: 'inference-api-7c9f8d6b5' })
    act(() => usePanes.getState().back('pane-1'))
    await userEvent.click(within(props).getByRole('link', { name: 'gpu-a100-node-03' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: NODES, namespace: '', name: 'gpu-a100-node-03' })
    act(() => usePanes.getState().back('pane-1'))
    await userEvent.click(within(props).getByRole('link', { name: 'inference-api' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: SAS, namespace: POD_NS, name: 'inference-api' })
    act(() => usePanes.getState().back('pane-1'))
    await userEvent.click(within(props).getByRole('link', { name: POD_NS }))
    expect(usePanes.getState().panes[0]).toMatchObject({ gvr: PODS, namespaces: [POD_NS], selection: null })
    act(() => usePanes.getState().back('pane-1'))

    // Volumes grouped by type, each group with its count.
    const vols = region('Pod Volumes')
    for (const [group, n] of [
      ['EmptyDir', 4],
      ['ConfigMap', 1],
      ['Secret', 1],
      ['Projected', 2],
      ['DownwardAPI', 1],
      ['PersistentVolumeClaim', 1],
    ] as const) {
      expect(within(vols).getByRole('button', { name: `${group} (${n})` })).toHaveAttribute('aria-expanded', 'true')
    }
    expect(within(vols).getByText('istio-ca-root-cert')).toBeInTheDocument()
    expect(within(vols).getByText('serviceAccountToken: istio-token (audience istio-ca, expires 43200s)')).toBeInTheDocument()
    await userEvent.click(within(vols).getByRole('link', { name: 'model-cache-pvc' }))
    expect(usePanes.getState().panes[0].selection).toEqual({ cluster: 'c1', gvr: PVCS, namespace: POD_NS, name: 'model-cache-pvc' })
    act(() => usePanes.getState().back('pane-1'))

    // Init containers first, then the main ones, each with a status circle.
    const inits = within(region('Init Containers'))
      .getAllByRole('region')
      .map((r) => r.getAttribute('aria-label'))
    expect(inits).toEqual(['Container istio-init', 'Container log-shipper'])
    const mains = within(region('Containers'))
      .getAllByRole('region')
      .map((r) => r.getAttribute('aria-label'))
    expect(mains).toEqual(['Container main', 'Container istio-proxy', 'Container model-warmup'])
    expect(within(container('istio-init')).getByTestId('container-status')).toHaveAttribute('data-color', 'grey')
    expect(within(container('main')).getByTestId('container-status')).toHaveAttribute('data-color', 'green')
    // A running native sidecar is coloured like a main container, not as initialising.
    const sidecar = container('log-shipper')
    expect(within(sidecar).getByTestId('container-status')).toHaveAttribute('data-color', 'green')
    expect(within(sidecar).getByText('sidecar')).toBeInTheDocument()
    expect(within(sidecar).getByText(/^Running, ready, started /)).toBeInTheDocument()
    // A container the kubelet has not reported yet: waiting, amber.
    const warmup = container('model-warmup')
    expect(within(warmup).getByTestId('container-status')).toHaveAttribute('data-color', 'amber')
    expect(within(warmup).getByText('Waiting (not reported yet)')).toBeInTheDocument()

    const main = container('main')
    expect(within(main).getByText('registry.example.com/ml/inference-server:2.4.1')).toBeInTheDocument()
    expect(within(main).getByText(/^Terminated: OOMKilled, exit code 137/)).toBeInTheDocument()
    expect(within(main).getByText('python3 -m inference.server')).toBeInTheDocument()
    expect(within(main).getByText('--model $(MODEL_ID) --port 8080')).toBeInTheDocument()
    // Requests and limits, GPUs marked as accelerators.
    const requests = within(main).getByTestId('requests')
    expect(requests).toHaveTextContent('cpu: 4')
    expect(requests).toHaveTextContent('memory: 24Gi')
    expect(within(requests).getByText('nvidia.com/gpu: 1')).toHaveAttribute('data-accelerator', 'true')
    expect(within(main).getByTestId('limits')).toHaveTextContent('nvidia.com/gpu: 1')
    // Mounts collapsed with a count.
    await userEvent.click(within(main).getByRole('button', { name: '4 Mounts' }))
    expect(within(main).getByText('/etc/inference/tls')).toBeInTheDocument()
    expect(within(main).getAllByText('ro')).toHaveLength(2)

    expect(await within(region('Events')).findByText('No events found')).toBeInTheDocument()
  })

  it('env valueFrom secretKeyRef shows reference only', async () => {
    await renderPod()
    const main = container('main')
    const env = within(main).getByRole('button', { name: '25 Environment Variables' })
    expect(env).toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(env)
    const row = (name: string) => within(main).getByTestId(`env-${name}`)
    expect(row('HF_TOKEN')).toHaveTextContent('HF_TOKEN')
    expect(row('HF_TOKEN')).toHaveTextContent('secretKeyRef: hf-credentials/token')
    expect(row('API_KEY')).toHaveTextContent('secretKeyRef: inference-api-keys/primary')
    expect(row('FEATURE_FLAGS')).toHaveTextContent('configMapKeyRef: inference-flags/flags')
    expect(row('POD_NAME')).toHaveTextContent('fieldRef: metadata.name')
    expect(row('MEMORY_LIMIT')).toHaveTextContent('resourceFieldRef: main/limits.memory')
    expect(row('MODEL_ID')).toHaveTextContent('meta-llama/Llama-3.1-8B-Instruct')
    expect(within(main).getByText('configMapRef: inference-config')).toBeInTheDocument()
    expect(within(main).getByText('secretRef: inference-secrets (prefix S3_)')).toBeInTheDocument()
  })

  it('probe chips show handler and thresholds', async () => {
    await renderPod()
    const main = container('main')
    const chips = (probe: string) =>
      within(within(main).getByRole('list', { name: `${probe} probe` }))
        .getAllByRole('listitem')
        .map((li) => li.textContent)
    expect(chips('Liveness')).toEqual([
      'http-get http://:15020/app-health/main/livez',
      'delay 30s',
      'timeout 5s',
      'period 10s',
      'success 1',
      'failure 3',
    ])
    expect(chips('Readiness')).toEqual([
      'http-get http://:15020/app-health/main/readyz',
      'delay 0s',
      'timeout 3s',
      'period 5s',
      'success 1',
      'failure 6',
    ])
    const sidecar = container('log-shipper')
    const sidecarChips = (probe: string) =>
      within(within(sidecar).getByRole('list', { name: `${probe} probe` }))
        .getAllByRole('listitem')
        .map((li) => li.textContent)
    expect(sidecarChips('Readiness')).toEqual(['grpc :9095 health', 'delay 0s', 'timeout 1s', 'period 5s', 'success 1', 'failure 3'])
    expect(sidecarChips('Liveness')).toEqual(['tcp :24224', 'delay 10s', 'timeout 1s', 'period 10s', 'success 1', 'failure 5'])
    const startup = within(within(main).getByRole('list', { name: 'Startup probe' })).getAllByRole('listitem')
    const full = `exec ${STARTUP_CMD.join(' ')}`
    expect(startup[0].textContent!.length).toBeLessThanOrEqual(81)
    expect(startup[0].textContent!.endsWith('…')).toBe(true)
    expect(startup[0]).toHaveAttribute('title', full)
    expect(startup.slice(1).map((li) => li.textContent)).toEqual(['delay 0s', 'timeout 5s', 'period 10s', 'success 1', 'failure 60'])
  })

  it('asks to forward the port of the button pressed', async () => {
    await renderPod()
    const main = container('main')
    expect(screen.getAllByRole('button', { name: /^Forward…/ })).toHaveLength(4)
    await userEvent.click(within(main).getByRole('button', { name: 'Forward… metrics: 9090/TCP' }))
    expect(useActionRequest.getState().request).toMatchObject({ action: 'forward', targets: [{ name: POD_NAME }], port: 'metrics' })
  })

  it('cannot forward on a read-only cluster', async () => {
    await renderPod({
      ListClusters: async () => [clusterInfo('c1', { tags: { production: false, readOnly: true } })],
    })
    for (const b of screen.getAllByRole('button', { name: /^Forward…/ })) {
      expect(b).toBeDisabled()
      expect(b.parentElement).toHaveAttribute('title', READ_ONLY_TOOLTIP)
    }
  })

  it('cannot forward a UDP port', async () => {
    await renderPod({}, { spec: { containers: [{ name: 'dns', ports: [{ containerPort: 53, protocol: 'UDP' }] }] } })
    const button = screen.getByRole('button', { name: 'Forward… 53/UDP' })
    expect(button).toBeDisabled()
    expect(button.parentElement).toHaveAttribute('title', TCP_ONLY_TOOLTIP)
  })

  it('metrics slot shows current usage from metrics-server', async () => {
    const { t } = await renderPod()
    const slot = region('Metrics')
    expect(await within(slot).findByText('250m')).toBeInTheDocument()
    expect(within(slot).getByText('1024Mi')).toBeInTheDocument()
    expect(t.calls.filter((c) => c[0] === 'PodMetrics')).toEqual([['PodMetrics', 'c1', [POD_NS]]])
  })

  it('shows usage in each container section and the Resources card', async () => {
    const { t } = await renderPod(
      {
        ContainerMetrics: async () => ({ app: { cpu: '100m', memory: '64Mi' }, sidecar: { cpu: '5m', memory: '8Mi' } }),
        PodResources: async () => ({
          lines: [{ name: 'cpu', capacity: '', allocatable: '', requested: '500m', limits: '1', requestedFraction: 0 }],
        }),
      },
      { metadata: { name: POD_NAME, namespace: POD_NS }, spec: { containers: [{ name: 'app' }, { name: 'sidecar' }] } },
    )
    expect(await within(container('app')).findByText('CPU 100m · Memory 64Mi')).toBeInTheDocument()
    expect(within(container('sidecar')).getByText('CPU 5m · Memory 8Mi')).toBeInTheDocument()
    expect(await screen.findByRole('progressbar', { name: 'CPU used' })).toHaveAttribute('aria-valuenow', '25')
    expect(t.calls.filter((c) => c[0] === 'ContainerMetrics')).toEqual([['ContainerMetrics', ISTIO_POD_REF]])
  })

  it('charts the pod, and each running container from the same two queries', async () => {
    const points = [{ t: 0, v: 1 }]
    const { t } = await renderPod(
      {
        QueryMetrics: async (q) => ({
          unit: 'cores',
          truncated: false,
          series: q.panel === 'cpu' ? [{ labels: { container: 'app' }, points }] : [],
        }),
      },
      {
        metadata: { name: POD_NAME, namespace: POD_NS },
        spec: { initContainers: [{ name: 'init' }, { name: 'proxy' }], containers: [{ name: 'app' }, { name: 'quiet' }] },
        status: {
          initContainerStatuses: [
            { name: 'init', state: { terminated: { exitCode: 0 } } },
            { name: 'proxy', state: { running: {} } },
          ],
        },
      },
    )
    const cpu = await within(container('app')).findByRole('group', { name: 'CPU chart' })
    await waitFor(() => expect(within(cpu).queryByText('Loading…')).toBeNull())
    expect(within(cpu).queryByText('No data')).toBeNull()
    expect(within(container('quiet')).getByRole('group', { name: 'CPU chart' })).toHaveTextContent('No data')
    expect(within(container('proxy')).getByRole('group', { name: 'CPU chart' })).toBeInTheDocument()
    expect(within(container('init')).queryByRole('group', { name: 'CPU chart' })).toBeNull()

    const base = { cluster: 'c1', target: 'pod', namespace: POD_NS, name: POD_NAME, range: '1h' }
    const sent = t.calls.filter((c) => c[0] === 'QueryMetrics').map((c) => c[1])
    expect(sent).toHaveLength(4)
    expect(sent).toEqual(expect.arrayContaining(['cpu', 'memory', 'network', 'filesystem'].map((panel) => ({ ...base, panel }))))
    expect(screen.queryByText(/Phase 3/)).toBeNull()
  })

  it('says a container is missing from a cut-off result, not that it has no data', async () => {
    await renderPod(
      {
        QueryMetrics: async () => ({ unit: 'cores', truncated: true, series: [{ labels: { container: 'other' }, points: [] }] }),
      },
      { metadata: { name: POD_NAME, namespace: POD_NS }, spec: { containers: [{ name: 'app' }] } },
    )
    const cpu = await within(container('app')).findByRole('group', { name: 'CPU chart' })
    expect(await within(cpu).findByText('Not among the series shown: the pod has too many containers.')).toBeInTheDocument()
    expect(within(cpu).queryByText(/Truncated/)).toBeNull()
  })

  it('polls no metrics while the pod has not loaded', async () => {
    const { t } = await renderPod({}, null)
    await new Promise((r) => setTimeout(r, 20))
    expect(t.calls.filter((c) => c[0] === 'PodMetrics' || c[0] === 'ContainerMetrics')).toEqual([])
  })

  it('says once in Containers why container usage is missing', async () => {
    await renderPod(
      {
        ContainerMetrics: async () => {
          throw new SparError('forbidden', 'cannot list pods.metrics.k8s.io')
        },
      },
      { metadata: { name: POD_NAME, namespace: POD_NS }, spec: { containers: [{ name: 'app' }, { name: 'sidecar' }] } },
    )
    expect(await within(region('Containers')).findAllByText('Container usage unavailable: cannot list pods.metrics.k8s.io')).toHaveLength(1)
  })

  it('never polls metrics on a cluster that is not connected', async () => {
    const { t } = await renderPod({ ListClusters: async () => [clusterInfo('c1', { state: 'disconnected' })] })
    expect(region('Metrics')).toHaveTextContent('Not connected')
    await new Promise((r) => setTimeout(r, 20))
    expect(t.calls.filter((c) => c[0] === 'PodMetrics' || c[0] === 'ContainerMetrics' || c[0] === 'Events' || c[0] === 'ConnectCluster')).toEqual([])
  })

  it('renders a minimal pod without crashing', async () => {
    await renderPod({}, { kind: 'Pod', metadata: { name: 'bare', namespace: 'default' } })
    expect(region('Containers')).toHaveTextContent('No containers')
    expect(region('Pod Volumes')).toHaveTextContent('No volumes')
  })

  it('shows Loading while the object is not here yet', async () => {
    await renderPod({}, null)
    await waitFor(() => expect(screen.getByText('Loading…')).toBeInTheDocument())
  })

  it('renders every value as text', async () => {
    const pod = istioPod()
    ;(pod.metadata as { labels: Record<string, string> }).labels['x'] = '<img src=x onerror=alert(1)>'
    const { container: root } = await renderPod({}, pod)
    await userEvent.click(screen.getByRole('button', { name: '5 Labels' }))
    expect(screen.getByText('x=<img src=x onerror=alert(1)>')).toBeInTheDocument()
    expect(root.querySelector('img')).toBeNull()
  })
})

vi.mock('@/lib/monaco', () => import('@/test/monacoMock'))

vi.mock('uplot', () => import('@/test/uplotMock'))

describe('PodOverview GPU panel', () => {
  const gpuPod = (phase: string) => {
    const pod = istioPod() as { spec: { containers: { resources?: unknown }[] }; status: { phase: string } }
    pod.spec.containers[0].resources = { limits: { 'nvidia.com/gpu': '1' } }
    pod.status.phase = phase
    return pod as unknown as Record<string, unknown>
  }
  const handlers: MemoryHandlers = { GPUMetrics: async () => ({ gpus: [], podMapping: false, dcgm: true }) }
  const unmapped = 'GPU-to-pod mapping is not enabled in the DCGM exporter'

  it('reads GPU metrics only for a pod that asks for a GPU', async () => {
    const pod = istioPod() as { spec: { containers: { resources?: unknown }[]; initContainers?: unknown[] } }
    for (const c of pod.spec.containers) delete c.resources
    pod.spec.initContainers = []
    const { t } = await renderPod(handlers, pod as unknown as Record<string, unknown>)
    await screen.findByRole('region', { name: 'Metrics' })
    expect(t.calls.filter((c) => c[0] === 'GPUMetrics')).toEqual([])
  })

  it('blames the mapping for a running pod', async () => {
    await renderPod(handlers, gpuPod('Running'))
    expect(await screen.findByText(unmapped)).toBeInTheDocument()
  })

  it('does not for a pending one, which holds no GPU yet', async () => {
    await renderPod(handlers, gpuPod('Pending'))
    expect(await screen.findByText('The DCGM exporter reports no GPU for this pod.')).toBeInTheDocument()
    expect(screen.queryByText(unmapped)).toBeNull()
  })
})
