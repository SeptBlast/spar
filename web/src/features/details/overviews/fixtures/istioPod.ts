import type { ObjectRef } from '@/transport/types'

/**
 * An Istio-injected GPU inference pod, modelled on a real one: the
 * istio-init init container, the `main` workload and the istio-proxy
 * sidecar, with rewritten probes, ports, six volume types, 25 env vars on
 * `main` (several valueFrom) and a GPU request. Names are made up.
 */
export const POD_NAME = 'inference-api-7c9f8d6b5-x2kqp'
export const POD_NS = 'ml-serving'

export const ISTIO_POD_REF: ObjectRef = {
  cluster: 'c1',
  gvr: { group: '', version: 'v1', resource: 'pods' },
  namespace: POD_NS,
  name: POD_NAME,
}

/** The startup probe's exec command: longer than the 80-character chip limit. */
export const STARTUP_CMD = [
  '/bin/sh',
  '-c',
  'python3 -c "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen(\'http://127.0.0.1:8080/v1/models\').status == 200 else 1)"',
]

const mainEnv = [
  { name: 'MODEL_ID', value: 'meta-llama/Llama-3.1-8B-Instruct' },
  { name: 'MODEL_REVISION', value: 'main' },
  { name: 'MAX_MODEL_LEN', value: '8192' },
  { name: 'MAX_BATCH_SIZE', value: '32' },
  { name: 'TENSOR_PARALLEL_SIZE', value: '1' },
  { name: 'GPU_MEMORY_UTILIZATION', value: '0.90' },
  { name: 'DTYPE', value: 'bfloat16' },
  { name: 'PORT', value: '8080' },
  { name: 'METRICS_PORT', value: '9090' },
  { name: 'LOG_LEVEL', value: 'info' },
  { name: 'HF_HOME', value: '/models/.cache' },
  { name: 'TRANSFORMERS_OFFLINE', value: '1' },
  { name: 'NCCL_DEBUG', value: 'WARN' },
  { name: 'CUDA_VISIBLE_DEVICES', value: '0' },
  { name: 'OMP_NUM_THREADS', value: '4' },
  { name: 'OTEL_EXPORTER_OTLP_ENDPOINT', value: 'https://otel-collector.observability:4317' },
  { name: 'OTEL_SERVICE_NAME', value: 'inference-api' },
  { name: 'HF_TOKEN', valueFrom: { secretKeyRef: { name: 'hf-credentials', key: 'token' } } },
  { name: 'API_KEY', valueFrom: { secretKeyRef: { name: 'inference-api-keys', key: 'primary', optional: false } } },
  { name: 'FEATURE_FLAGS', valueFrom: { configMapKeyRef: { name: 'inference-flags', key: 'flags' } } },
  { name: 'POD_NAME', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'metadata.name' } } },
  { name: 'POD_NAMESPACE', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'metadata.namespace' } } },
  { name: 'POD_IP', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'status.podIP' } } },
  { name: 'NODE_NAME', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'spec.nodeName' } } },
  { name: 'MEMORY_LIMIT', valueFrom: { resourceFieldRef: { containerName: 'main', resource: 'limits.memory', divisor: '1Mi' } } },
]

export function istioPod(): Record<string, unknown> {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: {
      name: POD_NAME,
      namespace: POD_NS,
      uid: '5d0c3a8e-2f61-4b8e-9a51-0c6b2e7d9f14',
      resourceVersion: '918273645',
      creationTimestamp: '2026-10-12T18:24:35Z',
      generateName: 'inference-api-7c9f8d6b5-',
      labels: {
        app: 'inference-api',
        'pod-template-hash': '7c9f8d6b5',
        'security.istio.io/tlsMode': 'istio',
        'service.istio.io/canonical-name': 'inference-api',
      },
      annotations: {
        'kubectl.kubernetes.io/default-container': 'main',
        'kubectl.kubernetes.io/last-applied-configuration': '{"apiVersion":"v1","kind":"Pod","metadata":{"name":"inference-api"}}',
        'prometheus.io/scrape': 'true',
        'sidecar.istio.io/status':
          '{"initContainers":["istio-init"],"containers":["istio-proxy"],"volumes":["workload-socket","istio-envoy","istio-data","istio-podinfo","istio-token","istiod-ca-cert"]}',
        'istio.io/rev': 'default',
      },
      ownerReferences: [
        {
          apiVersion: 'apps/v1',
          kind: 'ReplicaSet',
          name: 'inference-api-7c9f8d6b5',
          uid: 'a1b2c3d4-0000-4000-8000-000000000001',
          controller: true,
          blockOwnerDeletion: true,
        },
      ],
    },
    spec: {
      serviceAccountName: 'inference-api',
      nodeName: 'gpu-a100-node-03',
      restartPolicy: 'Always',
      nodeSelector: { 'nvidia.com/gpu.present': 'true' },
      tolerations: [
        { key: 'nvidia.com/gpu', operator: 'Exists', effect: 'NoSchedule' },
        { key: 'node.kubernetes.io/not-ready', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 300 },
        { key: 'node.kubernetes.io/unreachable', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 300 },
      ],
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [
              { matchExpressions: [{ key: 'nvidia.com/gpu.product', operator: 'In', values: ['NVIDIA-A100-SXM4-80GB', 'NVIDIA-H100-80GB-HBM3'] }] },
            ],
          },
          preferredDuringSchedulingIgnoredDuringExecution: [
            { weight: 50, preference: { matchExpressions: [{ key: 'topology.kubernetes.io/zone', operator: 'In', values: ['ap-south-1a'] }] } },
          ],
        },
      },
      initContainers: [
        {
          name: 'istio-init',
          image: 'docker.io/istio/proxyv2:1.23.2',
          args: ['istio-iptables', '-p', '15001', '-z', '15006', '-u', '1337', '-m', 'REDIRECT', '-i', '*', '-x', '', '-b', '*', '-d', '15090,15021,15020', '--log_output_level=default:info'],
          resources: { requests: { cpu: '10m', memory: '40Mi' }, limits: { cpu: '2', memory: '1Gi' } },
        },
        {
          // A native sidecar (restartPolicy: Always) with gRPC and TCP probes.
          name: 'log-shipper',
          image: 'fluent/fluent-bit:3.1.9',
          restartPolicy: 'Always',
          ports: [{ name: 'forward', containerPort: 24224, protocol: 'TCP' }],
          readinessProbe: { grpc: { port: 9095, service: 'health' }, periodSeconds: 5 },
          livenessProbe: { tcpSocket: { port: 24224 }, initialDelaySeconds: 10, failureThreshold: 5 },
          resources: { requests: { cpu: '50m', memory: '64Mi' } },
        },
      ],
      containers: [
        {
          name: 'main',
          image: 'registry.example.com/ml/inference-server:2.4.1',
          command: ['python3', '-m', 'inference.server'],
          args: ['--model', '$(MODEL_ID)', '--port', '8080'],
          ports: [
            { name: 'http', containerPort: 8080, protocol: 'TCP' },
            { name: 'metrics', containerPort: 9090, protocol: 'TCP' },
          ],
          env: mainEnv,
          envFrom: [{ configMapRef: { name: 'inference-config' } }, { prefix: 'S3_', secretRef: { name: 'inference-secrets' } }],
          resources: {
            requests: { cpu: '4', memory: '24Gi', 'nvidia.com/gpu': '1' },
            limits: { memory: '32Gi', 'nvidia.com/gpu': '1' },
          },
          livenessProbe: {
            httpGet: { path: '/app-health/main/livez', port: 15020, scheme: 'HTTP' },
            initialDelaySeconds: 30,
            timeoutSeconds: 5,
            periodSeconds: 10,
            successThreshold: 1,
            failureThreshold: 3,
          },
          readinessProbe: {
            httpGet: { path: '/app-health/main/readyz', port: 15020, scheme: 'HTTP' },
            timeoutSeconds: 3,
            periodSeconds: 5,
            successThreshold: 1,
            failureThreshold: 6,
          },
          startupProbe: { exec: { command: STARTUP_CMD }, periodSeconds: 10, failureThreshold: 60, timeoutSeconds: 5 },
          volumeMounts: [
            { name: 'model-cache', mountPath: '/models' },
            { name: 'dshm', mountPath: '/dev/shm' },
            { name: 'inference-tls', mountPath: '/etc/inference/tls', readOnly: true },
            { name: 'kube-api-access-8x2lq', mountPath: '/var/run/secrets/kubernetes.io/serviceaccount', readOnly: true },
          ],
        },
        {
          name: 'istio-proxy',
          image: 'docker.io/istio/proxyv2:1.23.2',
          args: ['proxy', 'sidecar', '--domain', '$(POD_NAMESPACE).svc.cluster.local', '--proxyLogLevel=warning', '--log_output_level=default:info'],
          ports: [{ name: 'http-envoy-prom', containerPort: 15090, protocol: 'TCP' }],
          env: [
            { name: 'PILOT_CERT_PROVIDER', value: 'istiod' },
            { name: 'CA_ADDR', value: 'istiod.istio-system.svc:15012' },
            { name: 'POD_NAME', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'metadata.name' } } },
            { name: 'POD_NAMESPACE', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'metadata.namespace' } } },
            { name: 'INSTANCE_IP', valueFrom: { fieldRef: { apiVersion: 'v1', fieldPath: 'status.podIP' } } },
            { name: 'ISTIO_CPU_LIMIT', valueFrom: { resourceFieldRef: { resource: 'limits.cpu', divisor: '0' } } },
          ],
          resources: { requests: { cpu: '100m', memory: '128Mi' }, limits: { cpu: '2', memory: '1Gi' } },
          readinessProbe: {
            httpGet: { path: '/healthz/ready', port: 15021, scheme: 'HTTP' },
            initialDelaySeconds: 1,
            timeoutSeconds: 3,
            periodSeconds: 15,
            successThreshold: 1,
            failureThreshold: 4,
          },
          volumeMounts: [
            { name: 'workload-socket', mountPath: '/var/run/secrets/workload-spiffe-uds' },
            { name: 'istiod-ca-cert', mountPath: '/var/run/secrets/istio' },
            { name: 'istio-data', mountPath: '/var/lib/istio/data' },
            { name: 'istio-envoy', mountPath: '/etc/istio/proxy' },
            { name: 'istio-token', mountPath: '/var/run/secrets/tokens' },
            { name: 'istio-podinfo', mountPath: '/etc/istio/pod' },
          ],
        },
        {
          // Freshly added: the kubelet has not reported a status for it yet.
          name: 'model-warmup',
          image: 'registry.example.com/ml/warmup:1.0.0',
          command: ['/warmup'],
        },
      ],
      volumes: [
        { name: 'workload-socket', emptyDir: {} },
        { name: 'istio-envoy', emptyDir: { medium: 'Memory' } },
        { name: 'istio-data', emptyDir: {} },
        { name: 'dshm', emptyDir: { medium: 'Memory', sizeLimit: '16Gi' } },
        {
          name: 'istio-podinfo',
          downwardAPI: {
            items: [
              { path: 'labels', fieldRef: { fieldPath: 'metadata.labels' } },
              { path: 'annotations', fieldRef: { fieldPath: 'metadata.annotations' } },
            ],
          },
        },
        {
          name: 'istio-token',
          projected: { sources: [{ serviceAccountToken: { audience: 'istio-ca', expirationSeconds: 43200, path: 'istio-token' } }] },
        },
        { name: 'istiod-ca-cert', configMap: { name: 'istio-ca-root-cert', defaultMode: 420 } },
        { name: 'inference-tls', secret: { secretName: 'inference-tls', defaultMode: 420 } },
        { name: 'model-cache', persistentVolumeClaim: { claimName: 'model-cache-pvc' } },
        {
          name: 'kube-api-access-8x2lq',
          projected: {
            defaultMode: 420,
            sources: [
              { serviceAccountToken: { expirationSeconds: 3607, path: 'token' } },
              { configMap: { name: 'kube-root-ca.crt', items: [{ key: 'ca.crt', path: 'ca.crt' }] } },
              { downwardAPI: { items: [{ path: 'namespace', fieldRef: { apiVersion: 'v1', fieldPath: 'metadata.namespace' } }] } },
            ],
          },
        },
      ],
    },
    status: {
      phase: 'Running',
      qosClass: 'Burstable',
      hostIP: '10.0.12.41',
      podIP: '10.42.3.17',
      podIPs: [{ ip: '10.42.3.17' }, { ip: 'fd00:42:3::17' }],
      startTime: '2026-10-12T18:24:36Z',
      conditions: [
        { type: 'PodReadyToStartContainers', status: 'True', lastTransitionTime: '2026-10-12T18:24:40Z' },
        { type: 'Initialized', status: 'True', lastTransitionTime: '2026-10-12T18:24:42Z' },
        { type: 'Ready', status: 'True', lastTransitionTime: '2026-10-12T18:27:10Z' },
        { type: 'ContainersReady', status: 'True', lastTransitionTime: '2026-10-12T18:27:10Z' },
        { type: 'PodScheduled', status: 'True', lastTransitionTime: '2026-10-12T18:24:35Z' },
        { type: 'DisruptionTarget', status: 'False', reason: 'NotDisrupted', lastTransitionTime: '2026-10-12T18:24:35Z' },
      ],
      initContainerStatuses: [
        {
          name: 'istio-init',
          image: 'docker.io/istio/proxyv2:1.23.2',
          ready: true,
          restartCount: 0,
          state: { terminated: { exitCode: 0, reason: 'Completed', startedAt: '2026-10-12T18:24:41Z', finishedAt: '2026-10-12T18:24:41Z' } },
        },
        {
          name: 'log-shipper',
          image: 'fluent/fluent-bit:3.1.9',
          ready: true,
          started: true,
          restartCount: 0,
          state: { running: { startedAt: '2026-10-12T18:24:42Z' } },
        },
      ],
      containerStatuses: [
        {
          name: 'main',
          image: 'registry.example.com/ml/inference-server:2.4.1',
          ready: true,
          started: true,
          restartCount: 2,
          state: { running: { startedAt: '2026-10-14T03:10:02Z' } },
          lastState: {
            terminated: { exitCode: 137, reason: 'OOMKilled', startedAt: '2026-10-13T22:01:15Z', finishedAt: '2026-10-14T03:09:58Z' },
          },
        },
        {
          name: 'istio-proxy',
          image: 'docker.io/istio/proxyv2:1.23.2',
          ready: true,
          started: true,
          restartCount: 0,
          state: { running: { startedAt: '2026-10-12T18:24:43Z' } },
        },
      ],
    },
  }
}
