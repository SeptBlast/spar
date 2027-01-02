// Wire types mirroring the Go backend's JSON encoding exactly. Field names
// follow the Go `json` tags. Go nil slices and maps encode as null; fields
// tagged omitempty are optional here and absent means empty.

/** apierr.Code — the only error codes the backend produces. */
export type ErrorCode =
  | 'unreachable'
  | 'forbidden'
  | 'conflict'
  | 'not_found'
  | 'invalid'
  | 'auth_expired'
  | 'internal'
  | 'unavailable'

export const ERROR_CODES: readonly ErrorCode[] = [
  'unreachable',
  'forbidden',
  'conflict',
  'not_found',
  'invalid',
  'auth_expired',
  'internal',
  'unavailable',
]

/** apierr.Error */
export interface ApiError {
  code: ErrorCode
  message: string
}

/** cluster.State */
export type ClusterState =
  | 'connecting'
  | 'ready'
  | 'degraded'
  | 'unreachable'
  | 'auth_expired'
  | 'disconnected'

export type AIPolicy = 'off' | 'local-only' | 'any'

/** config.AIProvider */
export interface AIProvider {
  name: string
  kind: 'anthropic' | 'openaicompat'
  baseURL?: string
  model: string
  local?: boolean
  contextWindow?: number
  priceInPerMTok?: number
  priceOutPerMTok?: number
  /** Read-only: a key is in the Keychain; the key itself never reaches the UI. */
  keySaved?: boolean
  /** Read-only: what the last Test found. */
  toolUse?: boolean
}

/** config.AI */
export interface AISettings {
  providers: AIProvider[]
  default?: string
  preview?: 'always' | 'first' | 'never'
  redact?: string[]
  logContent?: boolean
}

/** core.AIProviderStatus */
export interface AIProviderStatus {
  name: string
  keySaved: boolean
  toolUse: boolean
  problem?: string
}

/** core.AIRequest */
export interface AIRequest {
  feature: 'diagnose' | 'explain' | 'ask'
  /** Unset means the default provider. */
  provider?: string
  object?: ObjectRef
  clusters?: string[]
  text?: string
  threadId?: string
  /** Send exactly what PreviewAI returned under this id. */
  previewId?: string
  /** Names a PreviewAI call for CancelAIPreview. */
  cancelToken?: string
}

/** core.AIPreview: what StartAI would send, and where. */
export interface AIPreview {
  provider: string
  local: boolean
  body: string
  tokens: number
  /** Works once. */
  previewId: string
}

/** core.AIAnswer */
export interface AIAnswer {
  likelyCause: string
  evidence: { text: string; object: string; ref?: ObjectRef }[]
  nextSteps: string[]
  patch?: string
  /** The patch is for exactly this object and may be offered to Apply. */
  patchApplies?: boolean
  /** Why the patch cannot be applied. */
  patchBlocked?: string
  /** Of such a patch: the version of the object the model was shown. */
  resourceVersion?: string
}

/** core.AITool: a tool call of Ask, and on tool-result what came back. */
export interface AITool {
  id: string
  name: string
  args?: string
  result?: string
  isError?: boolean
}

/** core.AIEvent, the `ai` field of an AI session's data. */
export interface AIEvent {
  kind: 'text' | 'tool-call' | 'tool-result' | 'usage' | 'answer' | 'error'
  tool?: AITool
  threadId?: string
  /** Of an answer: the reply without its JSON block. */
  text?: string
  inputTokens?: number
  outputTokens?: number
  answer?: AIAnswer
  error?: ApiError
}

/** config.ClusterTags */
export interface ClusterTags {
  /** Unset means off on a production cluster and any otherwise. */
  aiPolicy?: AIPolicy
  /**
   * The kubeconfig file and context name a stored entry is for, which
   * SaveSettings goes by: cluster IDs can move. Only Settings carries them.
   */
  file?: string
  context?: string
  /** This cluster's own prices, used instead of Settings.costs entirely. */
  costs?: Costs
  production: boolean
  readOnly: boolean
  /** Privileged node shells are allowed; absent means no. */
  nodeShell?: boolean
  /** Avatar colour override (any CSS colour); absent means derived. */
  color?: string
  /** The Prometheus source; absent means detected. */
  metrics?: MetricsSource
}

/** config.MetricsSource; it never holds a secret. */
export interface MetricsSource {
  mode?: 'auto' | 'service' | 'url' | 'off'
  namespace?: string
  service?: string
  port?: string
  scheme?: string
  pathPrefix?: string
  url?: string
  tenant?: string
  auth?: 'none' | 'basic' | 'bearer'
  username?: string
  caFile?: string
}

/** core.MetricsSecretTarget: the cluster a secret was typed for; origin takes the typed URL. */
export interface MetricsSecretTarget {
  file: string
  context: string
  origin: string
}

/** core.MetricsSourceStatus */
export interface MetricsSourceStatus {
  mode: 'service' | 'url' | 'none'
  origin: 'configured' | 'detected'
  endpoint: string
  tenant: boolean
  secretSet: boolean
  dcgm: boolean
  candidates?: string[]
  problem?: string
}

/** core.MetricsQuery: one chart. */
export interface MetricsQuery {
  cluster: string
  target: 'pod' | 'container' | 'node'
  namespace: string
  /** The pod's or the node's name. */
  name: string
  container?: string
  panel: 'cpu' | 'memory' | 'network' | 'filesystem' | 'gpu-util' | 'gpu-fb' | 'gpu-temp' | 'gpu-power'
  range: '1h' | '6h' | '24h' | '7d'
}

/** metrics.Series: a point at every step of the range; v null is a gap. */
export interface MetricsLine {
  labels: Record<string, string> | null
  points: { t: number; v: number | null }[]
}

/** core.MetricsSeries */
export interface MetricsSeries {
  /** cores, bytes, bytes/s, percent, celsius or watts. */
  unit: string
  series: MetricsLine[] | null
  truncated: boolean
  /** A node chart's source: the node's own cgroup, or the sum of its containers. */
  basis?: 'node' | 'containers'
  /** Why there is no chart; shown in its place. */
  note?: string
}

/** core.GPUStat: one GPU or MIG instance; null is not reported. */
export interface GPUStat {
  /** '' when the series do not say which node. */
  node: string
  index: string
  /** The MIG GPU instance. */
  instance?: string
  uuid: string
  model: string
  util: number | null
  fbUsedMiB: number | null
  fbFreeMiB: number | null
  tempC: number | null
  powerW: number | null
  lastXid: number | null
  xids24h: number | null
  namespace?: string
  pod?: string
}

/** core.GPUMetricsResult */
export interface GPUMetricsResult {
  gpus: GPUStat[] | null
  podMapping: boolean
  dcgm: boolean
}

/** cluster.DetectProvider result. */
export type ClusterProvider = 'eks' | 'gke' | 'aks' | 'generic'

/** cluster.Info */
export interface ClusterInfo {
  id: string
  name: string
  server: string
  defaultNamespace: string
  file: string
  /** The configured kubeconfig file or folder the context came from. */
  source: string
  provider: ClusterProvider
  state: ClusterState
  message?: string
  tags: ClusterTags
  invalid?: boolean
  /** RFC3339 time the cluster was last Ready; absent if it never was. */
  lastReadyAt?: string
}

/** resources.GVR */
export interface GVR {
  group: string
  version: string
  resource: string
}

/** resources.ColumnHeader */
export interface ColumnHeader {
  name: string
  type: string
}

/** resources.Cat* */
export type ResourceCategory =
  | 'Workloads'
  | 'Config'
  | 'Network'
  | 'Storage'
  | 'Device Resources'
  | 'Access Control'
  | 'Cluster'
  | 'Custom Resources'
  | 'Other'

/** resources.ResourceType */
export interface ResourceType {
  gvr: GVR
  kind: string
  namespaced: boolean
  verbs: string[] | null
  category: ResourceCategory | string
  columns: ColumnHeader[] | null
}

/** resources.Accelerator */
export interface Accelerator {
  vendor: string
  family: string
  product: string
  memoryMiB: number
  mig: boolean
  resource: string
  count: number
  allocatable: number
}

/** resources.Status* */
export type RowStatus = 'ok' | 'warn' | 'error' | 'pending'

/** resources.ContainerState: one container of a Pod row (spec §6.5). */
export interface ContainerState {
  name: string
  init: boolean
  /** A native sidecar init container (restartPolicy: Always). */
  sidecar?: boolean
  /** Empty until the kubelet reports the container. */
  state: 'running' | 'waiting' | 'terminated' | ''
  ready: boolean
  reason: string
  exitCode: number
  restarts: number
}

/** resources.OwnerLink: the controller owner reference. */
export interface OwnerLink {
  apiVersion: string
  kind: string
  name: string
}

/** core.Usage: current metrics-server usage of a pod, node or container. */
export interface Usage {
  /** Millicores, e.g. "250m". */
  cpu: string
  /** Mi or Gi, e.g. "128Mi". */
  memory: string
}

/** stream.Row */
export interface Row {
  key: string
  uid: string
  cluster: string
  namespace: string
  name: string
  resourceVersion: string
  cells: string[] | null
  status: RowStatus | string
  /** RFC 3339 timestamp. */
  createdAt: string
  labels: Record<string, string> | null
  /** Set on Node rows that carry an accelerator only. */
  accelerator?: Accelerator
  /** Pod rows only: init containers first, in spec order. */
  containers?: ContainerState[]
  /** The controller owner reference, when there is one. */
  owner?: OwnerLink
  /** Pod rows only: server-side ⚠ reason (error waits, Evicted, OOMKilled). */
  warning?: string
  /** Pod rows only: when Ready turned False (RFC 3339); the UI warns after 5m. */
  notReadySince?: string
  /** Static pods only: the config hash their kubelet events carry as the UID. */
  mirrorUid?: string
}

/** stream.Query */
export interface Query {
  clusters: string[]
  gvr: GVR
  namespaces: string[]
  labelSelector: string
  search: string
}

/** stream.ObjectRef */
export interface ObjectRef {
  cluster: string
  gvr: GVR
  namespace: string
  name: string
}

/** ops.LogsRequest */
export interface LogsRequest {
  cluster: string
  namespace: string
  pod: string
  container: string
  follow: boolean
  previous: boolean
  timestamps: boolean
  tailLines?: number
  sinceSeconds?: number
}

/** ops.ExecRequest */
export interface ExecRequest {
  cluster: string
  namespace: string
  pod: string
  container: string
  command: string[]
}

/** ops.MultiLogsRequest: a workload (resource, name) or a label selector. */
export interface MultiLogsRequest {
  cluster: string
  namespace: string
  /** deployments, statefulsets, daemonsets, replicasets, jobs or services; '' uses selector. */
  resource: string
  name: string
  selector: string
  /** '' means every container. */
  container: string
  follow: boolean
  timestamps: boolean
  tailLines?: number
  sinceSeconds?: number
}

/** ops.DebugRequest */
export interface DebugRequest {
  cluster: string
  namespace: string
  pod: string
  /** The container whose process namespace is shared; '' for none. */
  target: string
  /** '' uses the configured debug image. */
  image: string
  command: string[]
}

/** What a port-forward points at. */
export interface PortForwardTarget {
  cluster: string
  namespace: string
  kind: 'Pod' | 'Service' | 'Deployment' | 'StatefulSet'
  name: string
  /** Number or name: a Service port for a Service, else a container port. */
  port: string
}

/** forward.Request */
export interface PortForwardRequest extends PortForwardTarget {
  /** Port on 127.0.0.1; 0 picks a free one. */
  localPort: number
}

export type PortForwardState = 'starting' | 'active' | 'reconnecting' | 'error' | 'stopped'

/** forward.Forward */
export interface PortForward extends PortForwardRequest {
  id: string
  /** Always on 127.0.0.1. */
  address: string
  pod: string
  podPort: number
  state: PortForwardState
  reason?: string
  savedId?: string
}

/** forward.Saved: bound to a kubeconfig file and context name. */
export interface SavedForward extends Omit<PortForwardTarget, 'cluster'> {
  id: string
  file: string
  context: string
  localPort: number
  /** The context's current cluster ID; empty while it is not loaded. */
  cluster: string
}

/** core.GetOptions */
export interface GetOptions {
  revealSecret: boolean
}

/** core.DeleteOptions */
export interface DeleteOptions {
  confirm: string
}

/** core.ActionOptions */
export interface ActionOptions {
  /** Production clusters: the object's name where the guard applies. */
  confirm: string
}

/** ops.DrainOptions */
export interface DrainOptions {
  ignoreDaemonSets: boolean
  deleteEmptyDirData: boolean
  force: boolean
  disableEviction: boolean
  /** -1 keeps each pod's own grace period. */
  gracePeriodSeconds: number
  timeoutSeconds: number
  /** Production clusters: the node's name. */
  confirm: string
}

/** A pod in a drain preview. */
export interface DrainPod {
  namespace: string
  name: string
  owner: string
  reason: string
  /** The blocking PodDisruptionBudget, if any. */
  pdb?: string
  /** A blocked pod the drain waits for; false makes the drain fail. */
  retryable: boolean
}

export interface DrainPlan {
  evict: DrainPod[] | null
  blocked: DrainPod[] | null
  warnings: string[] | null
}

export interface RolloutRevision {
  revision: number
  changeCause: string
  image: string[] | null
  /** RFC 3339 timestamp. */
  createdAt: string
  current: boolean
}

export interface DeleteResult {
  ref: ObjectRef
  error?: ApiError | null
}

/** core.Object */
export interface KubeObject {
  ref: ObjectRef
  yaml: string
  resourceVersion: string
  kind: string
}

/** core.EventItem */
export interface EventItem {
  type: string
  reason: string
  message: string
  source: string
  count: number
  /** RFC 3339 timestamp. */
  lastSeen: string
}

/** core.ResourceLine */
export interface ResourceLine {
  name: string
  capacity: string
  allocatable: string
  requested: string
  limits: string
  requestedFraction: number
  /** "slices" for MIG profiles; absent otherwise. */
  unit?: string
  /** Pod lines: some container sets no limit, so `limits` is empty. */
  limitUnbounded?: boolean
  /** Current use, filled by the UI from metrics-server. */
  usage?: string
}

/** core.ResourceSummary */
export interface ResourceSummary {
  lines: ResourceLine[] | null
  accelerator?: Accelerator
}

/** core.GPUInventoryRow */
export interface GPUInventoryRow {
  vendor: string
  family: string
  product: string
  mig: boolean
  unit: string
  nodes: number
  gpus: number
  allocatable: number
  requested: number
  free: number
  notReady: number
  cordoned: number
}

/** core.VolumeUsage: one mounted claim's filesystem (bytes; inodes are counts). */
export interface VolumeUsage {
  usedBytes: number
  capacityBytes: number
  availableBytes: number
  inodesUsed?: number
  inodes?: number
}

/** core.StorageClassUsage: the claims of one StorageClass. */
export interface StorageClassUsage {
  /** Empty for claims without a class. */
  name: string
  provisioner: string
  default?: boolean
  reclaimPolicy?: string
  allowExpansion?: boolean
  claims: number
  bound: number
  pending: number
  lost: number
  requestedBytes: number
  /** Capacity of the bound claims. */
  capacityBytes: number
  /** Usage and filesystem size of the usedClaims claims that reported it. */
  usedBytes: number
  usedCapacityBytes: number
  usedClaims: number
  /** Free capacity the CSI driver publishes, when poolReported. */
  poolBytes?: number
  poolReported?: boolean
}

/** core.StorageSummary */
export interface StorageSummary {
  classes: StorageClassUsage[]
  /** Mounted claims' usage, keyed "namespace/name". */
  volumes: Record<string, VolumeUsage>
  /** Why usage is missing or partial. */
  usageError?: string
  /** What else could not be read. */
  notices?: string[]
}

/** core.ClusterSummary */
export interface ClusterSummary {
  totals: ResourceLine[] | null
  gpus: GPUInventoryRow[] | null
}

/** config.Costs: request prices per hour. */
export interface Costs {
  /** Default USD. */
  currency?: string
  cpuCoreHour?: number
  memoryGiBHour?: number
  /** Keyed by GPU product, family or "default". */
  gpuHour?: Record<string, number>
}

/** core.CostLine */
export interface CostLine {
  namespace: string
  /** "Deployment/web"; absent on namespace rows. */
  owner?: string
  pods: number
  cpuHour: number
  memoryHour: number
  gpuHour: number
  /** Per hour. */
  total: number
  /** total × 730. */
  month: number
  /** Some GPU was priced by "default". */
  defaultGpu: boolean
  /** Some MIG slice is priced as a whole GPU. */
  mig?: boolean
}

/** core.CostSummary */
export interface CostSummary {
  /** Whose prices were used. */
  source: 'cluster' | 'default'
  currency: string
  /** False when no price is set. */
  priced: boolean
  namespaces: CostLine[]
  workloads: CostLine[]
  /** GPU products with no price and no default. */
  unpriced: string[]
  /** What is left out or could not be read. */
  notices?: string[]
}

/** core.Settings */
export interface Settings {
  /** Read-only: the config.yaml that is saved to, home written as "~". */
  configPath: string
  /** Files or folders; empty means defaultSources. */
  kubeconfigSources: string[]
  /** Read-only: the sources an empty list uses. */
  defaultSources: string[]
  /** Include cloudKubeconfigDir, the clusters added from cloud accounts. */
  cloudKubeconfigs: boolean
  /** Read-only. */
  cloudKubeconfigDir: string
  clusters: Record<string, ClusterTags>
  hotbar: string[]
  informerGraceSeconds: number
  logBufferLines: number
  metricsPollSeconds: number
  /** Debug container and node shell images; '' saves the default. */
  debugImage?: string
  nodeShellImage?: string
  costs?: Costs
  ai?: AISettings
  /** Read-only: why config.yaml was not loaded and defaults are in use. */
  configError?: string
  /** Read-only: what was odd about config.yaml; empty after a save. */
  configWarnings?: string[]
}

/** Desktop-only: where the local logs are and whether Spar crashed. */
export interface DiagnosticsInfo {
  logDir: string
  /** time is RFC 3339, UTC. */
  lastCrash?: { path: string; time: string; seen: boolean }
}

/** The latest release on GitHub. `latest` is empty when none is visible. */
export interface UpdateInfo {
  current: string
  latest: string
  newer: boolean
  url: string
  publishedAt: string
}

/** core.DebugInfo */
export interface DebugInfo {
  /** Spar release version, "dev" for a local build. */
  version: string
  activeInformers: number
  subscriptions: number
  sessions: number
}

export interface ArgoSyncOptions {
  /** '' syncs to the target revision. */
  revision: string
  prune: boolean
  dryRun: boolean
  confirm: string
}

export interface ArgoDestination {
  server: string
  name: string
  namespace: string
}

/** An out-of-sync, degraded or missing resource of an Application. */
export interface DriftResource {
  group: string
  version: string
  kind: string
  namespace: string
  name: string
  sync: string
  health: string
  message: string
}

/** One drifted object; the Argo fields are empty for Flux and vice versa. */
export interface DriftItem {
  ref: ObjectRef
  kind: string
  message: string
  sync: string
  health: string
  destination: ArgoDestination
  resources: DriftResource[] | null
  ready: string
  stalled: boolean
  suspended: boolean
}

export interface GitOpsDrift {
  items: DriftItem[] | null
  errors: string[] | null
}

export type Severity = 'critical' | 'high' | 'medium' | 'low'

/** security.CheckInfo */
export interface SecurityCheck {
  id: string
  title: string
  severity: Severity
  why: string
  remedy: string
}

/** security.Finding; id is stable across scans. */
export interface SecurityFinding {
  id: string
  check: string
  severity: Severity
  kind: string
  ref: ObjectRef
  title: string
}

/** core.SecurityQuery; '' matches everything. */
export interface SecurityQuery {
  namespace: string
  severity: string
  check: string
}

/** core.SecurityPosture */
export interface SecurityPosture {
  findings: SecurityFinding[]
  summary: { total: number; bySeverity: Record<string, number>; byCheck: Record<string, number> }
  checks: SecurityCheck[]
  /** Resources that could not be read; their checks did not run. */
  skipped: string[]
}

/** core.SecurityFix; before is empty for a new object. */
export interface SecurityFix {
  ref: ObjectRef
  before: string
  after: string
  resourceVersion: string
  created: boolean
  editable: boolean
}

export type TrivyReportType = 'vulnerability' | 'config-audit' | 'exposed-secret' | 'rbac-assessment'

export interface SeverityCounts {
  critical: number
  high: number
  medium: number
  low: number
  unknown: number
}

/** security.Report */
export interface TrivyReport {
  ref: ObjectRef
  type: TrivyReportType
  workloadKind: string
  workloadName: string
  container: string
  image: string
  counts: SeverityCounts
}

/** core.SecurityReports; types are the report kinds the cluster serves. */
export interface SecurityReports {
  types: TrivyReportType[]
  reports: TrivyReport[]
  skipped: string[]
}

export interface TrivyReportItem {
  id: string
  severity: string
  title: string
  detail: string
  package: string
  installed: string
  fixed: string
  target: string
  link: string
}

/** security.ReportDetail */
export interface TrivyReportDetail extends TrivyReport {
  items: TrivyReportItem[]
  truncated: number
}

/** helm.Release: the latest revision of one release. */
export interface HelmRelease {
  namespace: string
  name: string
  revision: number
  status: string
  chart: string
  chartVersion: string
  appVersion: string
  updated: string
}

/** helm.ReleaseDetail. Secret values in the manifest are masked. */
export interface HelmReleaseDetail extends HelmRelease {
  description: string
  notes: string
  /** The user's own values, YAML. */
  values: string
  /** What the templates saw, YAML. */
  computedValues: string
  manifest: string
}

export interface HelmRevision extends HelmRelease {
  description: string
}

/** One object that differs between two rendered manifests. */
export interface HelmObjectChange {
  /** Unique within one comparison. */
  id: string
  apiVersion: string
  kind: string
  namespace: string
  name: string
  /** kept: left in the cluster by its helm.sh/resource-policy. */
  change: 'added' | 'changed' | 'removed' | 'kept'
  current: string
  new: string
}

export interface HelmDiff {
  from: number
  to: number
  fromValues: string
  toValues: string
  fromManifest: string
  toManifest: string
  changes: HelmObjectChange[] | null
}

/** helm.Plan. Risks (deletions, scale to zero) need confirmation on production. */
export interface HelmPlan {
  chart: string
  chartVersion: string
  /** version, chartDigest and revision go back with the apply. */
  version: string
  chartDigest: string
  /** The release's latest revision; 0 for an install. */
  revision: number
  /** When that revision was deployed. */
  revisionDeployed: string
  current: string
  new: string
  changes: HelmObjectChange[] | null
  risks: string[] | null
  /** Not in the rendered manifest. */
  hooks: { kind: string; name: string; events: string[] | null }[] | null
  /** CRDs of crds/ an install creates if missing. */
  crds: string[] | null
}

/** helm.InstallRequest; chart is "repo/name" or "oci://...". */
export interface HelmInstallRequest {
  cluster: string
  namespace: string
  release: string
  chart: string
  /** Empty means latest. */
  version: string
  values: string
  wait: boolean
  timeoutSeconds: number
  rollbackOnFailure: boolean
  createNamespace: boolean
  confirm: string
  /** The preview's: the action is refused if either no longer matches. */
  chartDigest: string
  revision: number
  revisionDeployed: string
}

/** helm.UpgradeRequest; at most one of reuseValues and resetValues. */
export interface HelmUpgradeRequest extends Omit<HelmInstallRequest, 'createNamespace'> {
  reuseValues: boolean
  resetValues: boolean
}

export interface HelmUninstallOptions {
  keepHistory: boolean
  confirm: string
}

export interface HelmRepoSpec {
  name: string
  url: string
  username: string
  password: string
  caFile: string
}

export interface HelmRepo {
  name: string
  url: string
  username: string
  updated: string
}

export interface HelmChartVersion {
  repo: string
  name: string
  version: string
  appVersion: string
  description: string
}

export interface HelmChartRef {
  chart: string
  version: string
}

/** One problem of a manifest; line and column start at 1, endColumn is exclusive. */
export interface SchemaMarker {
  line: number
  column: number
  endColumn: number
  severity: 'error' | 'warning'
  message: string
}

/** Without a schema `available` is false and `reason` says why. */
export interface YAMLValidation {
  available: boolean
  reason: string
  markers: SchemaMarker[]
}

/** The recent Warning events about one object. */
export interface ObjectWarning {
  apiVersion: string
  kind: string
  namespace: string
  name: string
  uid: string
  reason: string
  message: string
  count: number
  /** RFC 3339 timestamp. */
  lastSeen: string
}

export interface WarningSummary {
  total: number
  objects: ObjectWarning[]
  /** Some events are still loading: a later call has them. */
  syncing?: boolean
}

export interface HelmChartInfo {
  name: string
  version: string
  appVersion: string
  description: string
  readme: string
  values: string
  versions: string[] | null
}

export type CloudProvider = 'eks' | 'gke' | 'aks'

/** core.CloudScope: an AWS profile, GCP project or Azure subscription. */
export interface CloudScope {
  value: string
  label: string
  default: boolean
}

export interface CloudScopeList {
  items: CloudScope[]
  warnings: string[]
}

/** Empty scope and region mean the CLI's defaults; region is EKS only. */
export interface CloudDiscoverRequest {
  id: string
  provider: CloudProvider
  scope: string
  region: string
}

export interface CloudCluster {
  key: string
  /** The cluster's identity in its cloud; one add takes it once. */
  id: string
  provider: CloudProvider
  name: string
  scope: string
  location: string
  resourceGroup?: string
  context: string
  server: string
  state: 'new' | 'added' | 'changed'
  /** What adding would change in the existing entry. */
  changes?: string[]
  /** The changes include the credential command or profile. */
  credentialChange?: boolean
  /** Why it cannot be added; absent means it can. */
  unsupported?: string
}

/** A context added earlier that the search no longer found. */
export interface CloudStale {
  path: string
  context: string
}

export interface CloudDiscovery {
  provider: CloudProvider
  scope: string
  region: string
  clusters: CloudCluster[]
  stale: CloudStale[]
  warnings: string[]
}

export interface CloudAddRequest {
  id: string
  keys: string[]
}

export interface CloudAddResult {
  added: { key: string; context: string; path: string; updated: boolean }[]
  failed: { key: string; error: string }[]
}

/**
 * core.API as bound by the Wails adapter: one method per API method, same
 * name and arguments without ctx. Every method returns a Promise.
 */
export interface ApiMethods {
  ListClusters(): Promise<ClusterInfo[] | null>
  ConnectCluster(id: string): Promise<void>
  /** Ends the connection; subscriptions end with unreachable "disconnected". Never dials. */
  DisconnectCluster(id: string): Promise<void>
  SetClusterTags(id: string, tags: ClusterTags): Promise<void>
  GetHotbar(): Promise<string[] | null>
  SetHotbar(ids: string[]): Promise<void>
  ListResourceTypes(clusterID: string): Promise<ResourceType[] | null>
  Subscribe(q: Query): Promise<string>
  SubscribeObject(ref: ObjectRef): Promise<string>
  Unsubscribe(id: string): Promise<void>
  Get(ref: ObjectRef, opts: GetOptions): Promise<KubeObject | null>
  Events(ref: ObjectRef): Promise<EventItem[] | null>
  Apply(ref: ObjectRef, yaml: string, resourceVersion: string): Promise<KubeObject | null>
  Delete(ref: ObjectRef, opts: DeleteOptions): Promise<void>
  /** Replaces one data key of a ConfigMap (text) or Secret (base64) at resourceVersion. */
  SetDataKey(ref: ObjectRef, key: string, value: string, resourceVersion: string): Promise<KubeObject | null>
  /** Deployment, StatefulSet, ReplicaSet; production scale to 0 needs confirm. */
  Scale(ref: ObjectRef, replicas: number, opts: ActionOptions): Promise<void>
  /** action: restart | pause | resume | undo; toRevision 0 means previous. */
  Rollout(ref: ObjectRef, action: string, toRevision: number): Promise<void>
  RolloutHistory(ref: ObjectRef): Promise<RolloutRevision[] | null>
  /** Returns the created Job's name. */
  TriggerCronJob(ref: ObjectRef): Promise<string>
  SuspendCronJob(ref: ObjectRef, suspend: boolean): Promise<void>
  Cordon(ref: ObjectRef, unschedulable: boolean): Promise<void>
  DrainPreview(ref: ObjectRef, opts: DrainOptions): Promise<DrainPlan>
  /** Returns a session id; progress arrives as session events. */
  Drain(ref: ObjectRef, opts: DrainOptions): Promise<string>
  /** Production clusters need confirm "delete <count>". */
  DeleteMany(refs: ObjectRef[], opts: DeleteOptions): Promise<DeleteResult[] | null>
  OpenLogs(req: LogsRequest): Promise<string>
  /** Builds an AI request and sends nothing. */
  PreviewAI(req: AIRequest): Promise<AIPreview>
  /** Sends it; the reply arrives as session-data events. */
  StartAI(req: AIRequest): Promise<string>
  /** Stops a running PreviewAI and its reads. */
  CancelAIPreview(token: string): Promise<void>
  OpenExec(req: ExecRequest): Promise<string>
  SessionInput(id: string, data: string): Promise<void>
  SessionResize(id: string, cols: number, rows: number): Promise<void>
  CloseSession(id: string): Promise<void>
  NodeResources(ref: ObjectRef): Promise<ResourceSummary>
  /** Effective pod requests and limits (scheduler rule + overhead). */
  PodResources(ref: ObjectRef): Promise<ResourceSummary>
  ClusterSummary(clusterID: string): Promise<ClusterSummary>
  StorageSummary(clusterID: string, namespaces: string[]): Promise<StorageSummary>
  CostSummary(clusterID: string, namespaces: string[]): Promise<CostSummary>
  /** Keyed "namespace/name"; not_found when metrics-server is not installed. */
  PodMetrics(clusterID: string, namespaces: string[]): Promise<Record<string, Usage> | null>
  /** Keyed by node name. */
  NodeMetrics(clusterID: string): Promise<Record<string, Usage> | null>
  /** One pod's usage, keyed by container name. */
  ContainerMetrics(ref: ObjectRef): Promise<Record<string, Usage> | null>
  /** Resolves the cluster's Prometheus source and probes it. */
  MetricsSource(clusterID: string): Promise<MetricsSourceStatus>
  /** Unsaved settings; the secret is used and not stored. */
  TestMetricsSource(clusterID: string, src: MetricsSource, secret: string): Promise<MetricsSourceStatus>
  /** Stores the direct URL's password or token in the Keychain; '' deletes it. conflict when the cluster is not as expected. */
  SetMetricsSecret(clusterID: string, secret: string, expect: MetricsSecretTarget): Promise<void>
  /** Saves the provider's API key in the Keychain; '' deletes it. conflict when its URL has another origin. */
  SetAIKey(provider: string, key: string, origin: string): Promise<void>
  /** Sends one small request to the saved provider. */
  TestAIProvider(provider: string): Promise<AIProviderStatus>
  /** One chart from the metrics source, up to now; not_found with the source's problem when there is none. */
  QueryMetrics(q: MetricsQuery): Promise<MetricsSeries>
  /** The DCGM GPUs of a node, or with node '' of the cluster; not_found without a source. */
  GPUMetrics(clusterID: string, node: string): Promise<GPUMetricsResult>
  Debug(): Promise<DebugInfo>
  GetSettings(): Promise<Settings>
  /** Validates (invalid), writes config.yaml and applies it live. */
  SaveSettings(s: Settings): Promise<void>
  ListKubeconfigFiles(): Promise<string[] | null>
  /** forbidden for a path outside the configured sources. */
  ReadKubeconfig(path: string): Promise<string>
  /** invalid with the parse error; keeps <path>.bak; audited. */
  WriteKubeconfig(path: string, content: string): Promise<void>
  RenameContext(path: string, oldName: string, newName: string): Promise<void>
  DeleteContext(path: string, name: string): Promise<void>
  SetContextNamespace(path: string, name: string, namespace: string): Promise<void>
  /** Logs of every pod of a workload or selector; session-data names its source. */
  OpenMultiLogs(req: MultiLogsRequest): Promise<string>
  /** Adds an ephemeral debug container and attaches a terminal to it. */
  OpenDebug(req: DebugRequest): Promise<string>
  /** A privileged pod on the node; deleted when the session ends. */
  OpenNodeShell(ref: ObjectRef): Promise<string>
  /** Called by each new page: closes the sessions an earlier page left open. */
  FrontendReady(): Promise<void>
  /** Listens on 127.0.0.1; state changes arrive as port-forward events. */
  StartPortForward(req: PortForwardRequest): Promise<PortForward>
  StopPortForward(id: string): Promise<void>
  ListPortForwards(): Promise<PortForward[] | null>
  ListSavedForwards(): Promise<SavedForward[] | null>
  /** Saves without starting. */
  SaveForward(req: PortForwardRequest): Promise<SavedForward>
  DeleteSavedForward(id: string): Promise<void>
  StartSavedForward(id: string): Promise<PortForward>
  /** namespace '' lists all namespaces. */
  HelmReleases(cluster: string, namespace: string): Promise<HelmRelease[] | null>
  /** revision 0 is the latest. */
  HelmRelease(cluster: string, namespace: string, name: string, revision: number): Promise<HelmReleaseDetail>
  HelmHistory(cluster: string, namespace: string, name: string): Promise<HelmRevision[] | null>
  HelmDiffRevisions(cluster: string, namespace: string, name: string, from: number, to: number): Promise<HelmDiff>
  /** Server-side dry runs: nothing changes. */
  HelmUpgradePreview(req: HelmUpgradeRequest): Promise<HelmPlan>
  HelmInstallPreview(req: HelmInstallRequest): Promise<HelmPlan>
  /** The four actions return a session id; progress arrives as session events. */
  HelmInstall(req: HelmInstallRequest): Promise<string>
  HelmUpgrade(req: HelmUpgradeRequest): Promise<string>
  HelmRollback(cluster: string, namespace: string, name: string, revision: number, opts: ActionOptions): Promise<string>
  HelmUninstall(cluster: string, namespace: string, name: string, opts: HelmUninstallOptions): Promise<string>
  HelmRepos(): Promise<HelmRepo[] | null>
  HelmAddRepo(repo: HelmRepoSpec): Promise<void>
  HelmRemoveRepo(name: string): Promise<void>
  /** An empty list updates every repository. */
  HelmUpdateRepos(names: string[]): Promise<void>
  /** Searches the cached indexes; never fetches. */
  HelmSearchCharts(query: string): Promise<HelmChartVersion[] | null>
  /** Downloads the chart. */
  HelmChartInfo(ref: HelmChartRef): Promise<HelmChartInfo>
  /** Checks YAML against the cluster's OpenAPI schema; changes nothing. */
  ValidateYAML(cluster: string, yaml: string): Promise<YAMLValidation>
  /** Warning events of the last hour by involved object; [] namespaces: all. */
  Warnings(cluster: string, namespaces: string[]): Promise<WarningSummary>
  /** Refused while an operation is requested (conflict); production prune needs confirm. */
  ArgoSync(ref: ObjectRef, opts: ArgoSyncOptions): Promise<void>
  ArgoRefresh(ref: ObjectRef, hard: boolean): Promise<void>
  /** reset (HelmRelease only) also clears its failure counts. */
  FluxReconcile(ref: ObjectRef, reset: boolean): Promise<void>
  FluxSuspend(ref: ObjectRef, suspend: boolean): Promise<void>
  /** Drifted Argo CD Applications and Flux objects that are stalled or not ready. */
  GitOpsDrift(clusterID: string): Promise<GitOpsDrift>
  /** Built-in posture checks on the informer cache; read-only. */
  SecurityPosture(cluster: string, query: SecurityQuery): Promise<SecurityPosture>
  /** The suggested change for one finding; changes nothing. */
  SecurityFix(ref: ObjectRef, check: string): Promise<SecurityFix>
  /** Trivy Operator reports; namespace '' lists all namespaces. */
  SecurityReports(cluster: string, namespace: string): Promise<SecurityReports>
  SecurityReport(ref: ObjectRef): Promise<TrivyReportDetail>
  // Cloud account discovery runs the user's aws, gcloud or az: call these only
  // on a button press. id names the run for CloudCancel.
  CloudScopes(id: string, provider: CloudProvider): Promise<CloudScopeList>
  CloudDiscover(req: CloudDiscoverRequest): Promise<CloudDiscovery>
  /** Writes discovered clusters (by key) to Spar's kubeconfigs; never connects. */
  CloudAdd(req: CloudAddRequest): Promise<CloudAddResult>
  CloudCancel(id: string): Promise<void>
}

export type ApiMethodName = keyof ApiMethods

/** Every bound method name, kept in sync with ApiMethods by the type below. */
export const API_METHODS = [
  'ListClusters',
  'ConnectCluster',
  'DisconnectCluster',
  'SetClusterTags',
  'GetHotbar',
  'SetHotbar',
  'ListResourceTypes',
  'Subscribe',
  'SubscribeObject',
  'Unsubscribe',
  'Get',
  'Events',
  'Apply',
  'Delete',
  'SetDataKey',
  'Scale',
  'Rollout',
  'RolloutHistory',
  'TriggerCronJob',
  'SuspendCronJob',
  'Cordon',
  'DrainPreview',
  'Drain',
  'DeleteMany',
  'OpenLogs',
  'OpenExec',
  'SessionInput',
  'SessionResize',
  'CloseSession',
  'NodeResources',
  'PodResources',
  'ClusterSummary',
  'StorageSummary',
  'CostSummary',
  'PodMetrics',
  'NodeMetrics',
  'ContainerMetrics',
  'MetricsSource',
  'TestMetricsSource',
  'SetMetricsSecret',
  'SetAIKey',
  'TestAIProvider',
  'PreviewAI',
  'StartAI',
  'CancelAIPreview',
  'QueryMetrics',
  'GPUMetrics',
  'Debug',
  'GetSettings',
  'SaveSettings',
  'ListKubeconfigFiles',
  'ReadKubeconfig',
  'WriteKubeconfig',
  'RenameContext',
  'DeleteContext',
  'SetContextNamespace',
  'OpenMultiLogs',
  'OpenDebug',
  'OpenNodeShell',
  'FrontendReady',
  'StartPortForward',
  'StopPortForward',
  'ListPortForwards',
  'ListSavedForwards',
  'SaveForward',
  'DeleteSavedForward',
  'StartSavedForward',
  'HelmReleases',
  'HelmRelease',
  'HelmHistory',
  'HelmDiffRevisions',
  'HelmUpgradePreview',
  'HelmInstallPreview',
  'HelmInstall',
  'HelmUpgrade',
  'HelmRollback',
  'HelmUninstall',
  'HelmRepos',
  'HelmAddRepo',
  'HelmRemoveRepo',
  'HelmUpdateRepos',
  'HelmSearchCharts',
  'HelmChartInfo',
  'ValidateYAML',
  'Warnings',
  'ArgoSync',
  'ArgoRefresh',
  'FluxReconcile',
  'FluxSuspend',
  'GitOpsDrift',
  'SecurityPosture',
  'SecurityFix',
  'SecurityReports',
  'SecurityReport',
  'CloudScopes',
  'CloudDiscover',
  'CloudAdd',
  'CloudCancel',
] as const satisfies readonly ApiMethodName[]

// Compile-time check that API_METHODS lists every ApiMethods key.
type _AllMethodsListed = Exclude<ApiMethodName, (typeof API_METHODS)[number]> extends never
  ? true
  : never
export const _allMethodsListed: _AllMethodsListed = true

// ---- Push events (event.Event), discriminated on `type` -------------------

export interface ClusterStateEvent {
  type: 'cluster-state'
  cluster: ClusterInfo
}

export interface SnapshotEvent {
  type: 'snapshot'
  subId: string
  /** omitempty: absent when there are no columns; treat as empty. */
  columns?: ColumnHeader[]
  /** omitempty: absent for an empty result; treat as empty. */
  rows?: Row[]
}

export interface ResyncEvent {
  type: 'resync'
  subId: string
  /** omitempty: absent when there are no columns; treat as empty. */
  columns?: ColumnHeader[]
  /** omitempty: absent for an empty result; treat as empty. */
  rows?: Row[]
}

export interface DeltaEvent {
  type: 'delta'
  subId: string
  added?: Row[]
  updated?: Row[]
  removed?: string[]
}

export interface ObjectEvent {
  type: 'object'
  subId: string
  object: Record<string, unknown>
}

export interface ObjectDeletedEvent {
  type: 'object-deleted'
  subId: string
}

/** A state of one source of a multi-pod log session. */
export type LogSourceState = 'streaming' | 'reconnecting' | 'ended' | 'skipped' | 'error'

/** Logs send `lines`; terminals send `data`. */
export interface SessionDataEvent {
  type: 'session-data'
  sessionId: string
  lines?: string[]
  data?: string
  /** Multi-pod logs: "pod/container" of the lines or of the state. */
  source?: string
  sourceState?: LogSourceState
  error?: ApiError
  /** AI sessions. */
  ai?: AIEvent
}

export interface SessionClosedEvent {
  type: 'session-closed'
  sessionId: string
  error?: ApiError
}

/** A privileged node shell pod could not be deleted. */
export interface NodeShellLeftoverEvent {
  type: 'node-shell-leftover'
  error: ApiError
}

export interface PortForwardEvent {
  type: 'port-forward'
  forward: PortForward
}

export type SparEvent =
  | NodeShellLeftoverEvent
  | PortForwardEvent
  | ClusterStateEvent
  | SnapshotEvent
  | ResyncEvent
  | DeltaEvent
  | ObjectEvent
  | ObjectDeletedEvent
  | SessionDataEvent
  | SessionClosedEvent

export type SparEventType = SparEvent['type']
