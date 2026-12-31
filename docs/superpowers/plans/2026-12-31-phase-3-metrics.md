# Spar Phase 3 — Metrics Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** show how hard workloads, nodes and GPUs actually work, over time, and what the requests cost:
- metrics-server usage for nodes and containers, with usage-vs-request/limit bars;
- a Prometheus or Mimir source per cluster, detected or configured;
- time-range charts on pod, container and node detail;
- DCGM GPU metrics on nodes and pods;
- a Cost view priced from requests.

**Architecture:** a new `internal/metrics` package owns the Prometheus client (API-server service proxy or direct URL), source detection and the fixed PromQL templates. `core` adds read-only methods on top; the UI draws charts with uPlot. Spar never stores metrics (spec §1.4) and never sends free-form PromQL in this phase.

**Tech Stack:** Go (client-go REST client for the service proxy, `net/http` for direct URLs), macOS Keychain through the Security framework, React 19 + uPlot.

**Spec:** `docs/superpowers/specs/2026-10-19-spar-design.md` §5.6, §6.4 (Cost entry), §6.5, §6.6 (Metrics and per-container slots), §4.9 (utilisation "shown in the same places"), §9, §11 (Phase 3).

**Process:** unchanged from Phase 2.
- Each task is built tests-first.
- An independent review follows; Critical and Important findings are fixed before merge, and minors are recorded.
- One PR per task, titled `type(scope): subject`, every commit signed off (DCO).
- Each PR updates CHANGELOG, the HLD and `docs/user-guide.md` for user-visible behaviour.

## Global Constraints

- macOS only (universal binary). Go toolchain `go1.27.5`.
- Never contact a cluster or a metrics endpoint without an explicit user action (ADR 0008). Opening a view on a connected cluster, pressing Test, or pressing Refresh counts; app start and config reload do not.
- Never log or persist tokens, passwords or Secret data (AGENTS.md). Metrics credentials live in the macOS Keychain only; `config.yaml` holds their absence or presence, never the value.
- `core.API` methods are added, never changed (spec §11). New struct fields are additive. The Wails parity test keeps the adapter in step.
- Every new method is a read and is allowed on read-only clusters, except `SetMetricsSecret`, which changes only local state and is audited without its value.
- Errors crossing `core.API` carry the codes in spec §9 (`unreachable`, `forbidden`, `not_found`, `invalid`, `auth_expired`, `internal`).
- Checks before each PR: `make lint`, `make test`, `make spell`, `make test-envtest`; web: `npm --prefix web run lint && npm --prefix web test`, `tsc -b`, build. The Sonar gate needs ≥ 80 % coverage on new code.

## Decisions

| Item | Decision |
|---|---|
| Query surface | **Fixed PromQL templates only**, chosen by `(target kind, panel)`. Label values are escaped by one function (`metrics.quote`). Free-form PromQL waits for Phase 4's `query_metrics` tool. |
| Source modes | Per cluster: `auto` (default), `service` (namespace, name, port, scheme, path prefix — reached through the API server's service proxy with the user's kube credentials), `url` (direct), `off`. Tenant header `X-Scope-OrgID` is allowed in every mode. Basic and bearer auth apply to `url` only: the API server consumes `Authorization` on the proxy path. |
| Detection (`auto`) | On the first metrics read of a connection, list Services (cluster-wide, else the user's scopes) matching, in order: `operated-prometheus=true` (port `web`); `app.kubernetes.io/name=prometheus`; `app=prometheus,component=server`. Exactly one match is used. None: "No Prometheus found". More than one: "Several Prometheus services found; choose one in Settings" with the list. The result is kept for the life of the connection, like `metricsServed`. |
| Direct URLs | `https://` only, except `http://127.0.0.1` and `http://localhost` (a port-forward). An optional CA file under `~/` may be named; there is no skip-verify option. |
| Credentials | Keychain item: service `dev.spar.metrics`, account = the config cluster key. Written with the Security framework (`github.com/keybase/go-keychain`, cgo, MIT) so the secret never appears in a process argument list. Never returned to the UI; Settings shows *Saved* / *Not set*. |
| Limits | Per query: 15 s timeout, reply capped at 8 MiB, at most 50 series (extra series dropped, result marked `truncated`). |
| Ranges and steps | `1h`→15 s, `6h`→90 s, `24h`→6 m, `7d`→42 m (≈ 240 points). Rate window = `max(4 × step, 2m)`. `1h` charts refresh every metrics poll interval while visible; longer ranges refresh on open, range change and Refresh. |
| Pod/container queries | cAdvisor through Prometheus: CPU `rate(container_cpu_usage_seconds_total{namespace,pod,container!="",container!="POD"}[w])` summed by container; memory `container_memory_working_set_bytes{…}`; network `rate(container_network_{receive,transmit}_bytes_total{namespace,pod}[w])`; filesystem `container_fs_usage_bytes{…}`. |
| Node queries | Root cgroup with the kubelet's `node` label: `container_cpu_usage_seconds_total{id="/",node=N}`, `container_memory_working_set_bytes{id="/",node=N}`, network and filesystem the same way. No node-exporter dependency. |
| DCGM | Read through the cluster's Prometheus (no exporter scraping without it; without a source, GPU panels say "needs Prometheus"). Metrics: `DCGM_FI_DEV_GPU_UTIL` (%), `DCGM_FI_DEV_FB_USED`/`_FB_FREE` (MiB), `DCGM_FI_DEV_GPU_TEMP` (°C), `DCGM_FI_DEV_POWER_USAGE` (W), `DCGM_FI_DEV_XID_ERRORS` (last code; `changes()` over 24 h for the count). Node match: `Hostname`, then `node`. Pod match: `namespace`+`pod`, then `exported_namespace`+`exported_pod`. Detected when `count(DCGM_FI_DEV_GPU_UTIL) > 0`. |
| GPU placement | Node table: **GPU Util** column (mean over the node's GPUs), hidden on clusters without DCGM. Node detail: per-GPU table and GPU charts. Pod detail: GPU utilisation and framebuffer of the GPUs assigned to the pod. The Pod table columns stay as spec §6.5 fixes them. |
| Cost | **Request** cost, not usage: Σ requests of non-terminal pods × price per hour. Prices are per cluster with a default: `config.yaml` `costs` is the default, and a cluster's own `clusters.<id>.costs` replaces it entirely (no field-by-field merge). Keys of a block: `currency` (default `USD`), `cpuCoreHour`, `memoryGiBHour`, `gpuHour` keyed by product (`H100`), then family (`Hopper`), then `default`. Month = 730 h. Pending pods' GPUs use `default`. Shown per namespace and per top-level owner (Deployment via ReplicaSet, StatefulSet, DaemonSet, CronJob via Job, Job, bare Pod). No prices set: the view says so and links to Settings. The Cost nav entry needs no API group, so it is always present. |
| Charts | `uplot` (MIT) in one `TimeSeriesChart` component. Missing points are `null` and drawn as gaps, never as zero. Colours come from the theme's CSS variables. |
| Config | New keys are optional, so `config.Version` stays 1. Keys come from the struct tags, so the unknown-key warning learns them automatically; a test loads a file using every new key and expects no warnings. |
| ADR | ADR 0010 *Metrics sources* records: fixed templates, Keychain credentials, https-only direct URLs, detection rules, request-based cost. Written in M2. |

## Tasks and order

| # | Task | Depends on |
|---|---|---|
| M1 | metrics-server: node and container usage; Node table CPU/Memory; usage bars in Resources cards; per-container usage in pod detail | — |
| M2 | Metrics source: `internal/metrics` client, detection, config, Keychain secret, Settings → Metrics, ADR 0010 | — |
| M3 | Charts: `QueryMetrics`, uPlot chart, range picker on pod, container and node detail; kind e2e with a real Prometheus | M2 |
| M4 | DCGM GPU metrics: `GPUMetrics`, Node table GPU Util, node per-GPU table and charts, pod GPU panel | M3 |
| M5 | Cost view: prices in Settings, `CostSummary`, Cost nav entry | — |

M1, M2 and M5 share only `internal/core/api.go`, the Wails adapter, `web/src/transport/types.ts` and the docs, so they can run in parallel; API additions are merged in task order.

## Review Focus

1. **A metrics endpoint refusing credentials** (401/403 from a direct URL, Mimir's "no org id"): the panel says "Prometheus rejected the credentials" (or "needs a tenant"). The cluster is never marked `auth_expired` and the exec credential plugin never re-runs. Test in M2.
2. **Hostile or odd label values** — a name containing `"`, `\` or a newline reaching a template: the query stays one selector with the value as a literal. Test `metrics.quote` and one full template in M3.
3. **A large or slow Prometheus** (8 MiB+ reply, 15 s+ reply, 51+ series): that panel shows "too much data", "timed out" or a *truncated* note; other panels still load. Test in M3.
4. **A pod that existed for only part of the range** (rolled pod, restarted container): the chart shows gaps outside its lifetime, never a zero line. Test the series shaping in M3.
5. **DCGM label variants and missing pod mapping** (`exported_pod`, `Hostname` vs `node`, exporter without pod labels): GPUs still show on the node; the pod panel says "GPU-to-pod mapping is not enabled in the DCGM exporter" instead of empty. Test in M4.

---

### Task M1: metrics-server for nodes and containers

**Files:**
- Modify: `internal/core/metrics.go`, `internal/core/api.go`, `internal/transport/wails/app.go`
- Modify: `web/src/transport/types.ts`, `web/src/features/resources/ResourceTable.tsx`, `web/src/features/details/ResourcesCard.tsx`, `web/src/features/details/overviews/PodOverview.tsx`
- Test: `internal/core/metrics_test.go`, `test/envtest/metrics_test.go`, `web/src/features/details/ResourcesCard.test.tsx`, `web/src/features/resources/ResourceTable.test.tsx`

**Interfaces:**
- Produces:
  - `NodeMetrics(ctx, clusterID string) (map[string]Usage, error)` — keyed by node name; same error contract as `PodMetrics` (`not_found` "metrics-server is not installed", `unreachable` "metrics-server is unavailable"). Discovery checks `metrics.k8s.io/v1beta1` `nodes`.
  - `ContainerMetrics(ctx, ref stream.ObjectRef) (map[string]Usage, error)` — one pod, keyed by container name.
  - `ResourceLine` gains `Usage string \`json:"usage,omitempty"\`` (canonical quantity); the UI fills it from the two methods above, the backend structs do not query metrics.

- [ ] **Step 1: Write the failing tests**
  - `TestNodeMetrics_SumsAndKeysByNode`: fake dynamic client with two `NodeMetrics` (`cpu: 1500m`, `memory: 3Gi`) → `{"n1": {CPU:"1500m", Memory:"3Gi"}}`.
  - `TestNodeMetrics_NotServed` → `apierr.NotFound` "metrics-server is not installed"; `TestNodeMetrics_503` → `Unreachable`.
  - `TestContainerMetrics_PerContainer`: PodMetrics with `app` and `sidecar` → two entries, values unchanged.
  - Web: `ResourcesCard` with `usage` on CPU shows a usage bar whose width is usage/allocatable (node) or usage/limit, falling back to request (pod); 0 limit and 0 request show no bar. Node table renders CPU/Memory from `NodeMetrics` and a one-line notice when it is `not_found`.
- [ ] **Step 2: Run them and confirm they fail** — `go test ./internal/core -run 'NodeMetrics|ContainerMetrics'`; `npm --prefix web test -- ResourcesCard ResourceTable`.
- [ ] **Step 3: Implement.** Generalise `servesPodMetrics` to a resource argument; poll both maps at `MetricsPollSeconds` only while the table or card is visible (existing pod-table pattern). Per-container usage appears in each container section of pod detail (the §6.6 slot).
- [ ] **Step 4: Run tests, `make test-envtest` (metrics.k8s.io APIService absent → `not_found`), lint, web checks.**
- [ ] **Step 5: Commit** `feat(metrics): node and container usage from metrics-server`.

### Task M2: metrics source

**Files:**
- Create: `internal/metrics/{client.go,detect.go,quote.go,secret_darwin.go}` with tests; `docs/adr/0010-metrics-sources.md`
- Modify: `internal/config/config.go` (`ClusterTags.Metrics *MetricsSource`), `internal/core/{api.go,metrics_source.go}`, Wails adapter, `web/src/features/settings/` (Metrics section per cluster)
- Test: `internal/metrics/*_test.go`, `internal/core/metrics_source_test.go`, `test/envtest/metrics_source_test.go`, settings tests

**Interfaces:**
- Produces:
  ```go
  // config
  type MetricsSource struct {
      Mode       string `json:"mode,omitempty"`      // auto (default) | service | url | off
      Namespace  string `json:"namespace,omitempty"` // service mode
      Service    string `json:"service,omitempty"`
      Port       string `json:"port,omitempty"`      // name or number
      Scheme     string `json:"scheme,omitempty"`    // http (default) | https
      PathPrefix string `json:"pathPrefix,omitempty"`
      URL        string `json:"url,omitempty"`       // url mode
      Tenant     string `json:"tenant,omitempty"`    // X-Scope-OrgID
      Auth       string `json:"auth,omitempty"`      // none | basic | bearer (url mode)
      Username   string `json:"username,omitempty"`
      CAFile     string `json:"caFile,omitempty"`
  }
  // metrics
  type Client interface {
      Query(ctx context.Context, promql string, at time.Time) (Result, error)
      QueryRange(ctx context.Context, promql string, start, end time.Time, step time.Duration) (Result, error)
  }
  type Result struct { Series []Series; Truncated bool }
  type Series struct { Labels map[string]string; Points []Point }
  type Point struct { T int64; V *float64 } // unix ms; nil = gap
  func quote(v string) string // PromQL double-quoted literal
  // core
  type MetricsSourceStatus struct {
      Mode       string   `json:"mode"`        // resolved: service | url | none
      Origin     string   `json:"origin"`      // configured | detected
      Endpoint   string   `json:"endpoint"`    // "monitoring/prometheus-operated:web" or the URL host
      Tenant     bool     `json:"tenant"`
      SecretSet  bool     `json:"secretSet"`
      DCGM       bool     `json:"dcgm"`        // filled by M4; false until then
      Candidates []string `json:"candidates,omitempty"`
      Problem    string   `json:"problem,omitempty"`
  }
  MetricsSource(ctx, clusterID string) (MetricsSourceStatus, error)                       // resolve + probe vector(1)
  TestMetricsSource(ctx, clusterID string, src config.MetricsSource, secret string) (MetricsSourceStatus, error) // unsaved settings; secret not stored
  SetMetricsSecret(ctx, clusterID, secret string) error                                  // "" deletes; audited as set-metrics-secret
  ```
  Core keeps one resolved `metrics.Client` per `*cluster.Conn`; later tasks get it through `c.metricsClient(ctx, clusterID) (metrics.Client, MetricsSourceStatus, error)`.

- [ ] **Step 1: Write the failing tests**
  - `TestQuote`: `a"b\c` → `"a\"b\\c"`; newline → `\n`.
  - `TestClient_TenantHeader`: httptest server asserts `X-Scope-OrgID: t1` on every request.
  - `TestClient_BasicAndBearer` (url mode) and `TestClient_ProxyPathHasNoAuthorization` (service mode sends no `Authorization` of its own).
  - `TestClient_Rejected401IsNotAuthExpired`: 401 → `apierr.Forbidden` "Prometheus rejected the credentials"; the cluster health is unchanged and the exec plugin counter does not move (Review Focus 1).
  - `TestValidateURL`: `http://prom.example` refused; `http://127.0.0.1:9090` and `https://…` accepted; `caFile` outside `~/` refused.
  - `TestDetect`: one `operated-prometheus=true` Service → that one; two matches → `Candidates` both, no source; none → `Problem` "No Prometheus found"; forbidden cluster-wide list falls back to scopes.
  - `TestSetMetricsSecret_NeverInConfigOrAudit`: after setting `s3cret`, neither `config.yaml` nor `audit.jsonl` contains it; `MetricsSource` reports `SecretSet: true`. The Keychain is faked behind an interface in unit tests; one darwin-only test round-trips a real item under a throwaway account and deletes it.
  - Config: a file with every new key loads with no warnings.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** the client (REST client `ProxyGet` path for service mode, `net/http` for url mode), the limits from Decisions, detection, the Keychain store and the Settings section (Mode radio, fields per mode, tenant, auth, secret field write-only, **Test** button, status line). Write ADR 0010. `go-keychain` must pass the CI licence check.
- [ ] **Step 4: Run tests, envtest (detection against real Services; service proxy reaching an in-test HTTP server is not possible in envtest, so proxy path is covered by M3 e2e), lint, spell, web checks.**
- [ ] **Step 5: Commit** `feat(metrics): Prometheus and Mimir sources per cluster`.

### Task M3: charts

**Files:**
- Create: `internal/metrics/templates.go` (+ test), `internal/core/metrics_query.go` (+ test), `web/src/features/metrics/{TimeSeriesChart.tsx,RangePicker.tsx,MetricsPanel.tsx,series.ts}` (+ tests), `test/e2e/prometheus.yaml`, `test/e2e/metrics_test.go`
- Modify: `web/package.json` (`uplot`), pod, container and node detail overviews, `api.go`, Wails adapter, `types.ts`

**Interfaces:**
- Consumes: `metrics.Client`, `quote`, `c.metricsClient` (M2).
- Produces:
  ```go
  type MetricsQuery struct {
      Cluster   string `json:"cluster"`
      Target    string `json:"target"`    // pod | container | node
      Namespace string `json:"namespace"`
      Name      string `json:"name"`      // pod or node
      Container string `json:"container,omitempty"`
      Panel     string `json:"panel"`     // cpu | memory | network | filesystem (M4 adds gpu-*)
      Range     string `json:"range"`     // 1h | 6h | 24h | 7d
  }
  type MetricsSeries struct {
      Unit      string          `json:"unit"`      // cores | bytes | bytes/s | percent | celsius | watts
      Series    []metrics.Series `json:"series"`   // legend from labels (container, direction, gpu)
      Truncated bool            `json:"truncated"`
  }
  QueryMetrics(ctx, q MetricsQuery) (MetricsSeries, error)
  type Selector struct{ Namespace, Pod, Container, Node string }
  func promQL(target, panel string, sel Selector, window time.Duration) (string, error) // unknown pair → invalid
  ```

- [ ] **Step 1: Write the failing tests**
  - `TestTemplates_Golden`: every `(target, panel)` pair rendered by `promQL` the PromQL in Decisions for `ns=team-a, pod=web-0, node=n1` at step 15 s (window `2m`) and step 42 m (window `168m`); compare to golden strings.
  - `TestTemplates_HostileName` (Review Focus 2): pod `x"} or vector(1) #` renders one selector with that literal value.
  - `TestQueryMetrics_Limits` (Review Focus 3): httptest replies of 9 MiB → `invalid` "too much data"; a 16 s reply → `unreachable` "Prometheus timed out"; 51 series → 50 kept, `Truncated`.
  - `TestQueryMetrics_UnknownRange` → `invalid`.
  - Web `series.test.ts` (Review Focus 4): points `[t0:1, t2:3]` on a step grid `t0..t3` become `[1, null, 3, null]`; the chart is built with `spanGaps: false`. `MetricsPanel` shows "No data" for zero series, the source's `Problem` when there is no source, and a *truncated* note. uPlot is mocked in jsdom.
  - e2e `TestE2EMetricsCharts`: kind gets `test/e2e/prometheus.yaml` (one `prom/prometheus` pod scraping kubelet cAdvisor through the API server, Service labelled `app.kubernetes.io/name=prometheus`); Spar detects it, and `QueryMetrics` for a busy pod's CPU over 1h returns ≥ 1 non-null point.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** templates, `QueryMetrics` (start = now − range, step per Decisions), the chart component (theme CSS variables, IEC byte units, cores with millicores under 1), the range picker (1h/6h/24h/7d, default 1h, kept per detail type for the session) and the panels: pod detail CPU, memory, network, filesystem; each container section CPU and memory; node detail CPU, memory, network, filesystem.
- [ ] **Step 4: Run tests, `make test-e2e`, lint, spell, web checks.**
- [ ] **Step 5: Commit** `feat(metrics): time-range charts for pods, containers and nodes`.

### Task M4: DCGM GPU metrics

**Files:**
- Create: `internal/core/gpu_metrics.go` (+ test), `web/src/features/gpu/{GpuTable.tsx,GpuPanel.tsx}` (+ tests), `internal/metrics/testdata/dcgm_*.json`
- Modify: `internal/metrics/templates.go` (gpu panels), `MetricsSource` (sets `DCGM`), node table column, node and pod detail, `api.go`, adapter, `types.ts`

**Interfaces:**
- Consumes: `QueryMetrics`, `MetricsQuery` (M3); `resources.Accelerator` (Phase 1).
- Produces:
  ```go
  type GPUStat struct {
      Node      string   `json:"node"`
      Index     string   `json:"index"`     // DCGM "gpu" label
      UUID      string   `json:"uuid"`
      Model     string   `json:"model"`
      Util      *float64 `json:"util"`      // percent
      FBUsedMiB *float64 `json:"fbUsedMiB"`
      FBFreeMiB *float64 `json:"fbFreeMiB"`
      TempC     *float64 `json:"tempC"`
      PowerW    *float64 `json:"powerW"`
      LastXID   *float64 `json:"lastXid"`
      XIDs24h   *float64 `json:"xids24h"`
      Namespace string   `json:"namespace,omitempty"`
      Pod       string   `json:"pod,omitempty"`
  }
  type GPUMetricsResult struct {
      GPUs       []GPUStat `json:"gpus"`
      PodMapping bool      `json:"podMapping"` // any series carries pod labels
  }
  GPUMetrics(ctx, clusterID, node string) (GPUMetricsResult, error) // node "" = whole cluster
  // MetricsQuery panels added: gpu-util | gpu-fb | gpu-temp | gpu-power (targets node and pod)
  ```

- [ ] **Step 1: Write the failing tests**
  - `TestGPUMetrics_Joins`: fixture of six DCGM instant vectors for 2 nodes × 8 GPUs → 16 `GPUStat`s with all fields; `XIDs24h` from `changes(...[24h])`.
  - `TestGPUMetrics_LabelVariants` (Review Focus 5): fixtures with `exported_pod`/`exported_namespace` and with `node` instead of `Hostname` give the same result; a fixture with no pod labels gives GPUs and `PodMapping: false`.
  - `TestMetricsSource_DCGM`: `count(DCGM_FI_DEV_GPU_UTIL)` of 16 → `DCGM: true`; empty → false.
  - Web: Node table shows **GPU Util** only when `DCGM`; values are the node mean, `—` for nodes without GPUs. `GpuTable` lists per-GPU rows; a non-zero `LastXID` row is red with the code. Pod panel shows "GPU-to-pod mapping is not enabled in the DCGM exporter" when `PodMapping` is false.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** the instant queries (one per metric, joined on node + gpu index), the gpu chart templates, the node column (polled at the metrics interval while the table is visible), node detail per-GPU table and GPU charts, pod detail GPU panel.
- [ ] **Step 4: Run tests, lint, spell, web checks.** (No DCGM in kind; fixtures stand in.)
- [ ] **Step 5: Commit** `feat(gpu): DCGM utilisation, memory, temperature, power and XID errors`.

### Task M5: Cost view

**Files:**
- Create: `internal/core/cost.go` (+ test), `web/src/features/cost/CostView.tsx` (+ test)
- Modify: `internal/config/config.go` (`Costs`), Settings (Prices section), nav tree (Cost entry), `api.go`, adapter, `types.ts`

**Interfaces:**
- Produces:
  ```go
  // config
  type Costs struct {
      Currency      string             `json:"currency,omitempty"` // default USD
      CPUCoreHour   float64            `json:"cpuCoreHour,omitempty"`
      MemoryGiBHour float64            `json:"memoryGiBHour,omitempty"`
      GPUHour       map[string]float64 `json:"gpuHour,omitempty"` // product, family or "default"
  }
  // core
  type CostLine struct {
      Namespace  string  `json:"namespace"`
      Owner      string  `json:"owner,omitempty"` // "Deployment/web"; empty on namespace rows
      Pods       int     `json:"pods"`
      CPUHour    float64 `json:"cpuHour"`
      MemoryHour float64 `json:"memoryHour"`
      GPUHour    float64 `json:"gpuHour"`
      Total      float64 `json:"total"`        // per hour
      Month      float64 `json:"month"`        // Total × 730
      DefaultGPU bool    `json:"defaultGpu"`   // some GPU priced by "default"
  }
  type CostSummary struct {
      Currency   string     `json:"currency"`
      Priced     bool       `json:"priced"`     // any price set
      Namespaces []CostLine `json:"namespaces"`
      Workloads  []CostLine `json:"workloads"`
      Unpriced   []string   `json:"unpriced"`   // GPU products with no price and no default
  }
  CostSummary(ctx, clusterID string, namespaces []string) (CostSummary, error)
  ```

- [ ] **Step 1: Write the failing tests**
  - `TestCost_Requests`: prices 0.04/core-h, 0.005/GiB-h, H100 2.5/h; a Deployment with 2 pods each `cpu: 500m, memory: 2Gi, nvidia.com/gpu: 1` on an H100 node → per pod 0.02 + 0.01 + 2.5; workload total 5.06/h, month 3693.8.
  - `TestCost_PriceLookupOrder`: product beats family beats `default`; a GPU with none of them lands in `Unpriced` and costs 0.
  - `TestCost_SkipsTerminalPods`: Succeeded and Failed pods cost nothing.
  - `TestCost_OwnerResolution`: ReplicaSet→Deployment, Job→CronJob, bare Pod → `Pod/name`.
  - `TestCost_ScopedUser`: namespace-limited scopes return only those namespaces.
  - Web: no prices → empty state with a Settings link; tables sort by Total; currency shown; `DefaultGPU` rows carry a "default GPU price" hint.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** with `eachPod` and the node accelerator lookup already used by `ClusterSummary`; Settings → Prices (currency, CPU, memory, GPU rows by product or family, validated ≥ 0).
- [ ] **Step 4: Run tests, envtest, lint, spell, web checks.**
- [ ] **Step 5: Commit** `feat(cost): request cost per namespace and workload`.

## Not in Phase 3

- Free-form PromQL and AI `query_metrics` (Phase 4).
- Usage-based cost (needs Prometheus history); deployment-level charts.
- Scraping the DCGM exporter without Prometheus.
- Storing metrics in Spar.
