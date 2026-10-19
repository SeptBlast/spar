# Spar — Design Spec

| | |
|---|---|
| **Status** | Approved design, pending written-spec review |
| **Date** | 2026-10-19 |
| **Author** | Devesh Kumar |
| **Repo** | `github.com/SeptBlast/spar` (private) |
| **Scope** | Whole product at design level; Phase 1 at implementation level |

---

## 1. Purpose

Spar is a Kubernetes IDE built from scratch. It aims for feature parity with Lens while modernising the experience and including AI assistance as a core, unpaywalled capability.

### 1.1 Why

Lens (Mirantis) has moved a growing set of features behind paid "Pro / Premium / AI Premium" tiers. OpenLens, the community build, was archived in 2024 and is pinned to an outdated Electron and Kubernetes client. Freelens and Headlamp are viable, but neither combines all three of:

1. a fast, shared backend cache that scales to 10k+ objects per cluster,
2. built-in, provider-agnostic AI diagnosis with strong data-safety controls,
3. one codebase that runs both as a local desktop app and as a shared, SSO-protected team server.

Spar is that combination.

### 1.2 Clean-room boundary

Spar is an independent implementation. It **does not** copy, decompile, patch or reverse-engineer Lens code or binaries. Lens, k9s, Freelens and Headlamp are used as references for *features and UX* only. Code from open-source projects may be reused **only** where its licence allows, with attribution.

### 1.3 Users and success

- **Primary user (now):** an infra engineer operating many clusters across providers: on-prem RKE2 (prod-01, ss-inw02, ss-inw03), EKS (UAT/prod), NetBird-routed contexts, GPU fleets (L40S / H100 / B200).
- **Secondary (Phase 5):** an infra team sharing one deployed instance behind Keycloak SSO.

Spar succeeds when it fully replaces Lens and k9s for daily cluster operations. In particular:
- every existing kubeconfig context works, including exec-auth;
- large lists are instant;
- GPU workloads are visible as first-class;
- "why is this broken?" can be answered in one click without leaking secrets.

### 1.4 Non-goals

- Not a CI/CD or GitOps tool. Spar shows Argo CD and Flux objects as CRDs, but does not reconcile them.
- Not a cluster provisioner. Spar does not create clusters.
- Not a long-term metrics store. Spar queries existing metrics-server and Prometheus/Mimir.
- No user accounts, licensing, or telemetry, ever.

---

## 2. Prior art: how k9s and Lens fetch data

Verified against `derailed/k9s` (`internal/watch/factory.go`) and `freelensapp/freelens` (`packages/core/src/main/cluster/freelens-k8s-proxy-server*`, `common/cluster-frames*`).

### 2.1 k9s — Go informer cache, polled UI

```
kube-apiserver ──watch──▶ dynamic SharedInformers (in-memory) ◀──List() every ~2s── TUI
```
- `watch.Factory` wraps `dynamicinformer.NewFilteredDynamicSharedInformerFactory`, one per namespace.
- Dynamic/unstructured objects keyed by GVR, so all kinds and CRDs share one code path.
- Lazy: `ForResource()` starts an informer on first view. `CanForResource()` checks RBAC first.
- The UI polls the cache on a ticker (`refreshRate`, about 2s) and redraws. There's no push.

### 2.2 Lens / Freelens — authenticating proxy, renderer-side watches

```
kube-apiserver ◀── k8s-proxy (per cluster, creds) ◀── local HTTPS router
Renderer (React+MobX, iframe per cluster) ── ?watch=1 streams ──▶ KubeObjectStore per kind
```
- The Electron main process runs a local authenticating proxy per cluster.
- The renderer opens watches itself and holds the cache in MobX stores.
- Shell uses node-pty with `kubectl exec`. Helm uses a bundled binary. Metrics use PromQL through the proxy.

### 2.3 What Spar takes

| Concern | k9s | Lens | **Spar** |
|---|---|---|---|
| Cache location | Go | Browser | **Go** |
| Resource model | Dynamic/GVR | Typed per kind | **Dynamic/GVR** |
| Watch lifecycle | Lazy per view | Per store | **Lazy, ref-counted, idle grace** |
| UI updates | 2s poll | Push | **Push, batched diffs** |
| Credentials | In-process | Local proxy | **In-process, no listening port (desktop)** |
| Shell / Helm | client-go | node-pty + binaries | **client-go `remotecommand` + Helm SDK** |
| Cross-cluster / AI context | No | No | **Yes (shared backend cache)** |

---

## 3. Architecture

### 3.1 Overview

One Go core, two entry points, one React UI.

```
                ┌──────────────── React UI (TS, Vite) ────────────────┐
                │  views · tables · editor · terminal · AI panel      │
                │  transport.ts ── WailsTransport | WsTransport       │
                └──────────────┬──────────────────────┬───────────────┘
                   Wails bindings+events      HTTPS + WebSocket
                ┌──────────────┴──────┐   ┌──────────┴──────────────┐
                │ cmd/spar (desktop)  │   │ cmd/spar-server (web)   │
                └──────────────┬──────┘   └──────────┬──────────────┘
                               └──────── core.API ───┘
          ┌──────────┬─────────┬─────────┬──────┴───┬──────────┬────────┐
       cluster    cache     stream      ops       helm      metrics     ai
```

- **`core.API`** is the only contract between the UI and the backend. Both entry points are thin adapters over it.
- **Desktop mode** (`cmd/spar`): Wails bindings for request/response, Wails events for pushes. **No TCP listener.**
- **Server mode** (`cmd/spar-server`, Phase 5): JSON-RPC over WebSocket for request/response and pushes, plus HTTP for auth callbacks, static assets and port-forward paths.
- The frontend selects its transport at boot. No other UI code knows which mode it's in.

### 3.2 Technology

| Layer | Choice | Reason |
|---|---|---|
| Backend language | Go (current stable) | `client-go`, Helm SDK and `kubectl` libraries are native Go |
| K8s access | `client-go` dynamic client + dynamic informers, discovery, `remotecommand`, `portforward` | Same proven model as k9s; CRDs come for free |
| Desktop shell | Wails (v2 or v3, whichever is stable at Phase 1 start; decided in the plan) | Native webview, small binary, no Electron |
| Frontend | React 19 + TypeScript + Vite | |
| Tables | TanStack Table + TanStack Virtual | 10k rows, virtualised |
| Editor | Monaco (YAML, with schema validation from OpenAPI) | |
| Terminal | xterm.js (+ fit addon) | |
| UI kit | Tailwind CSS + shadcn/ui | Modern, themeable, accessible |
| Charts (Phase 3) | uPlot | Fast time-series rendering |
| Helm (Phase 2) | `helm.sh/helm/v3` SDK | No bundled binary |
| AI (Phase 4) | `anthropic-sdk-go`; an OpenAI-compatible HTTP client | See §7 |

### 3.3 Repository layout

```
spar/
├── cmd/
│   ├── spar/                desktop entry (Wails)
│   └── spar-server/         server entry (Phase 5)
├── internal/
│   ├── core/                API interface + implementation (facade)
│   ├── cluster/             kubeconfig loading/watching, contexts, connections, health
│   ├── cache/               dynamic informer manager, ref counting, transforms
│   ├── stream/              subscription hub, filtering, row computation, batching
│   ├── resources/           discovery, GVR registry, column definitions
│   ├── ops/                 logs, exec, port-forward, scale, rollout, drain…
│   ├── helm/                Helm SDK wrapper (Phase 2)
│   ├── metrics/             metrics-server, Prometheus/Mimir, DCGM (Phase 3)
│   ├── ai/                  providers, context builder, redaction, tools (Phase 4)
│   ├── audit/               append-only audit log
│   ├── config/              ~/.spar config, cluster tags, policies
│   └── transport/
│       ├── wails/           desktop adapter
│       └── ws/              server adapter (Phase 5)
├── web/                     React app
│   └── src/
│       ├── transport/       Transport interface + Wails/WS impls
│       ├── features/        clusters, resources, details, logs, terminal, palette…
│       └── components/      shared UI
├── docs/
│   ├── superpowers/specs/   design specs
│   └── adr/                 architecture decision records
└── test/
    ├── envtest/             API-server-backed integration tests
    └── e2e/                 kind-based end-to-end tests
```

### 3.4 `core.API` shape

Illustrative. The final signatures are fixed in the Phase 1 plan.

```go
type API interface {
    // clusters
    ListClusters(ctx) ([]ClusterInfo, error)
    ConnectCluster(ctx, clusterID) error
    SetClusterTags(ctx, clusterID, Tags) error          // production, read-only, ai-policy

    // discovery
    ListResourceTypes(ctx, clusterID) ([]ResourceType, error) // GVR, kind, namespaced, verbs, columns

    // streams
    Subscribe(ctx, Query) (SubscriptionID, error)       // pushes Snapshot then Delta events
    Unsubscribe(ctx, SubscriptionID) error

    // objects
    Get(ctx, ObjectRef) (*Object, error)
    Apply(ctx, ObjectRef, yaml []byte, resourceVersion string) (*Object, error)
    Delete(ctx, ObjectRef, DeleteOptions) error

    // sessions
    OpenLogs(ctx, LogsRequest) (SessionID, error)
    OpenExec(ctx, ExecRequest) (SessionID, error)
    SessionInput(ctx, SessionID, []byte) error
    SessionResize(ctx, SessionID, cols, rows uint16) error
    CloseSession(ctx, SessionID) error
}
```

Pushes are a single tagged event stream: `snapshot`, `delta`, `resync`, `cluster-state`, `session-data`, `session-closed`, `error`.

---

## 4. Data flow

```
UI: subscribe{clusters, gvr, namespaces, labelSel, search} ──▶ stream.Hub
                                                                 │ ref++ on (cluster,gvr,scope)
                                                                 ▼
                                     cache.Manager ── start dynamic informer if absent
                                                                 │ list+watch (transform)
kube-apiserver ════ watch events ══▶ informer store ── event ──▶ Hub: filter → row → coalesce
                                                                 │ every 150 ms
UI ◀── snapshot, then delta{added[], updated[], removed[]} ──────┘
```

### 4.1 Subscriptions and informers

- A **Query** is: one or more clusters, a GVR, a namespace set (empty means all), an optional label selector and an optional search string.
- An **informer key** is `(cluster, GVR, scope)`, where scope is `cluster-wide` or a namespace.
- **Scope selection:** if the identity can `list` and `watch` the GVR cluster-wide (checked with `SelfSubjectAccessReview`), use one cluster-wide informer. Otherwise use one informer per requested namespace, as k9s does.
- **Reference counting:** each subscription holds references on the informers it needs. At refcount 0 a **60s grace timer** starts, and it is cancelled if the informer is re-acquired. When it expires the informer stops and its store is released.
- **Filtering** by namespace, label and search is done in the hub, against the store. Search matches name, namespace, labels and the status text of computed columns.

### 4.2 Rows, not objects

- For list streams, the hub sends **rows**: `{uid, cluster, namespace, name, resourceVersion, cells[], status: ok|warn|error|pending, age}`.
- Cells come from the column definitions in §4.6.
- The **full object** is sent only for single-object subscriptions (the detail panel).

### 4.3 Batching and backpressure

- Events are combined per subscription in **150ms windows**, keyed by UID, and the last state wins. A delete removes any pending add or update for the same UID.
- Each subscription has a **bounded queue** (default 2,000 pending changes). If it overflows, the queue is discarded and a `resync` (full snapshot) is sent.

### 4.4 Memory controls

- The informer `SetTransform` strips `metadata.managedFields` and the `kubectl.kubernetes.io/last-applied-configuration` annotation.
- **Secrets** are watched as `PartialObjectMetadata` only (metadata informer). Values are fetched on demand when the user reveals them, and never cached.
- **WatchList streaming** is enabled when the server supports it (Kubernetes 1.32+), to reduce memory spikes during initial list.

### 4.5 Writes

- Apply (edit), delete and actions call the API directly through the dynamic client.
- YAML edits are a `PUT` that includes the original `resourceVersion`. A `409 Conflict` shows a three-way view: yours, theirs, and a re-apply option.
- **No optimistic UI.** The view updates when the watch event arrives. A spinner covers the gap.

### 4.6 Discovery and columns

- Discovery is cached per cluster (memory plus `~/.spar/cache/discovery/<cluster>`). It refreshes on connect and whenever a CRD is added or changed, via a CRD informer.
- **Columns:**
  - built-in definitions for core kinds (Pods, Deployments, Nodes, Services…) matching `kubectl get` plus Lens extras such as restarts, CPU and memory;
  - `additionalPrinterColumns` for CRDs (JSONPath evaluated against the unstructured object);
  - fallback: Name, Namespace, Age.

### 4.7 Cluster connections and health

- **Kubeconfig sources:** `$KUBECONFIG` / `~/.kube/config` plus user-added files and folders. They are watched with fsnotify and reloaded on change.
- Exec credential plugins (`aws eks get-token`, kubelogin, etc.) are supported through client-go.
- **Health states:** `connecting → ready → degraded → unreachable | auth-expired`.
  - `degraded` means some informers are failing (for example RBAC is denied on some GVRs).
  - `auth-expired` means 401s or an exec plugin failure. It offers a "re-authenticate" action that re-runs the plugin.
- Connections are lazy. A cluster isn't contacted until it's opened or pinned.

### 4.8 Cross-cluster queries

A Query with several clusters fans out to an informer per cluster. The hub merges them into one stream, with a `cluster` column prepended. If the clusters disagree on the columns for that resource (for example, different CRD versions), the merged query is rejected with `invalid` and the UI falls back to side-by-side panes (§6.2).

### 4.9 Accelerators (GPU-first)

Spar treats accelerators as a first-class resource, alongside CPU, memory and ephemeral storage. This is a **Phase 1** feature, not part of the Phase 3 metrics work.

**Accelerator resources.** Any extended resource from this list counts as an accelerator:

| Vendor | Resource names |
|---|---|
| NVIDIA | `nvidia.com/gpu`, `nvidia.com/mig-<profile>` (e.g. `nvidia.com/mig-1g.10gb`) |
| AMD | `amd.com/gpu` |
| Intel | `gpu.intel.com/i915`, `gpu.intel.com/xe`, `habana.ai/gaudi` |
| Google | `google.com/tpu` |
| AWS | `aws.amazon.com/neuron`, `aws.amazon.com/neuroncore` |

The list lives in one table in `internal/resources`, so adding a vendor is a one-line change.

**Product and family detection**, per node. The first source that applies wins:
1. **Explicit family label:** `nvidia.com/gpu.family` (GPU Feature Discovery, e.g. `hopper`, `ada-lovelace`, `blackwell`), or `amd.com/gpu.family`.
2. **Product label**, mapped to a family through a built-in table:
   - Product labels: `nvidia.com/gpu.product` (e.g. `NVIDIA-H100-80GB-HBM3`), `amd.com/gpu.product-name`, `cloud.google.com/gke-accelerator`, `cloud.google.com/gke-tpu-accelerator`.
   - Family table: H100/H200/H800/GH200 → Hopper; B100/B200/GB200 → Blackwell; A100/A30/A10/A40/A16 → Ampere; L40S/L40/L4/RTX 6000 Ada → Ada Lovelace; T4 → Turing; V100 → Volta; MI300/MI250/MI210 → CDNA.
3. **Vendor only:** the extended resource is present but no product label exists. The family is shown as `Unknown (<vendor>)`.

The node also reports `nvidia.com/gpu.memory` and `nvidia.com/gpu.count` when present. MIG-partitioned nodes are flagged as MIG. The physical GPU count comes from `nvidia.com/gpu.count`, and the MIG slices are listed per profile.

**What every node row carries:**
- `accelerator`: `{vendor, family, product, memoryMiB?, mig}`;
- `Accelerator` column, e.g. `H100 80GB · Hopper`;
- `GPUs` column, `allocatable/capacity` of the node's physical accelerator resource (e.g. `8/8`).

The UI uses `vendor` and `family` to draw the accelerator icon (§6.1). Rows of nodes without accelerators carry no `accelerator` field.

**Pods and workloads:**
- Pod rows have a `GPUs` column: the sum of accelerator requests across containers, with the resource name in a tooltip.
- The pod detail panel's Resources section lists requests and limits per container. Accelerator rows appear next to CPU, memory and ephemeral storage.

**Resource summaries** (`core.API.NodeResources`, `core.API.ClusterSummary`):
- **Node:** capacity, allocatable, requested and limits for CPU, memory, ephemeral storage, pods and every accelerator resource. Requested and limits are the sums over non-terminal pods scheduled on the node (`spec.nodeName`).
- **Cluster:** the same totals, plus a GPU inventory grouped by family and product: node count, GPU count, allocatable, requested and free.
- Utilisation (DCGM) is not part of this; it comes in Phase 3 (§5.6) and is shown in the same places.

### 4.10 Multiple live contexts

Several clusters can be **live at the same time**: connected, with their own informers and health, and visible side by side. Spar does not have a single "current context" as Lens does.
- The backend already keeps one connection and one set of informers per cluster (§4.1, §4.7). Live clusters cost only what their open views subscribe to.
- The UI decides which clusters are live (§6.2). Closing a cluster's last pane releases its subscriptions, and the normal informer grace period applies.
- Each cluster keeps its own guards, so `production` and `readOnly` tags apply per pane.

---

## 5. Operations

Long-running operations are **sessions**. Each has an ID and is multiplexed over the same transport. A session closes when its UI tab closes, its subscription is released, or the client disconnects.

### 5.1 Logs
- Single pod/container: follow, previous, timestamps, `sinceSeconds`, `tailLines`.
- **Multi-pod (Phase 2):** logs for a workload or label selector. A pod informer adds new pods to the stream automatically. Each source is colour-coded.
- Lines are batched (50ms or 500 lines). The UI ring buffer defaults to 100k lines and is configurable.
- The UI offers search and highlight, regex filter, pause, wrap and download.

### 5.2 Shell
- `remotecommand` with the WebSocket executor, falling back to SPDY. Supports TTY and resize via `TerminalSizeQueue`.
- Container picker, with `/bin/sh` → `/bin/bash` → custom command.
- **Debug container (Phase 2):** ephemeral container with a configurable image (default `busybox`), for distroless pods.
- **Node shell (Phase 2):** a short-lived privileged pod pinned to the node, using `nsenter -t 1 -m -u -i -n -p`. The image is configurable, the UI labels it as privileged, and the pod is deleted when the session closes or on next start if it was orphaned (labelled `spar.dev/node-shell`).

### 5.3 Port-forward (Phase 2)
- Uses client-go `portforward`. Targets are a pod, or a Service that resolves to a ready backing pod.
- **Auto-reconnect:** when the target pod goes away, Spar re-resolves the Service or owner and reconnects.
- **Desktop:** binds only to `127.0.0.1`, on a chosen or random port.
- **Server:** exposed as `/pf/{id}/` and bound to the creating user's session.
- Saved forwards live in `~/.spar/forwards.json`.

### 5.4 Helm (Phase 2)
- Release list (all namespaces) with status, chart, app version, revision and updated time.
- Values view and edit, diff between revisions, history, rollback, uninstall.
- Upgrade with a values editor and a **rendered-manifest diff preview** before applying.
- Repository management (HTTP and OCI), chart search, and install with a values editor.

### 5.5 Workload and node actions (Phases 1–2)
- **Phase 1:** edit YAML, delete (any resource).
- **Phase 2:**
  - scale;
  - rollout restart / pause / resume / undo;
  - CronJob trigger and suspend;
  - cordon / uncordon;
  - drain via `k8s.io/kubectl/pkg/drain`, with a **preview** listing the pods to be evicted and PDB blockers before confirming.

### 5.6 Metrics (Phase 3)
- **metrics-server:** CPU and memory columns plus usage-vs-request/limit bars for pods and nodes.
- **Prometheus provider:**
  - auto-detected (kube-prometheus-stack service discovery) or configured per cluster;
  - accessed through the API service proxy or a direct URL;
  - supports **`X-Scope-OrgID`** for Mimir/Cortex;
  - supports basic and bearer auth.
- **GPU:** if the DCGM exporter is detected, nodes and pods show GPU utilisation, framebuffer memory, temperature, power and XID errors. Per-GPU breakdown appears on the node detail view.
- Charts on detail panels cover 1h, 6h, 24h and 7d.

### 5.7 Safety guards (all phases)
- **Cluster tags** in `~/.spar/config.yaml`:
  - `production: true`: red accent across the UI, plus **type-the-name confirmation** for delete, drain, scale-to-0 and Helm uninstall/rollback;
  - `readOnly: true`: every mutating API and UI action is disabled, enforced in `core`, not just hidden in the UI. Opening a shell (exec) also counts as mutating and is refused, because a shell can change anything;
  - `aiPolicy: off | local-only | any` (see §7.4).
- **Audit log:**
  - desktop writes append-only JSONL to `~/.spar/audit.jsonl`;
  - server mode writes it to stdout (§8.5);
  - each entry has `{ts, user, cluster, verb, gvr, namespace, name, result, error?}` and is written for every mutation and session open (exec, node-shell, port-forward).

---

## 6. UI / UX

- **Layout:**
  - left: a cluster rail (icons with health dots, pinned clusters);
  - then: a resource sidebar grouped like Lens (Workloads, Config, Network, Storage, Access Control, Custom Resources, Helm);
  - main: tabbed workspace;
  - right: detail panel that can be collapsed;
  - bottom: dock for logs, terminals and AI threads.
- **⌘K command palette:** jump to any resource type, any object by name (across open clusters), any action ("restart deployment…", "drain node…"), or any cluster.
- **Keyboard-first:** `j/k` to move, `enter` for details, `e` to edit, `l` logs, `s` shell, `d` describe, `ctrl-d` delete, `/` search. Every binding is visible in the palette.
- **Tables:** virtualised, sortable, column toggle, multi-select for bulk delete and restart. Status is colour-coded and readable in both themes.
- **Detail panel:** Overview (key fields, conditions, owner chain, related objects), YAML (Monaco, schema-validated), Events, and Logs/Shell shortcuts.
- **Themes:** light, dark and system, using accessible contrast tokens.
- **Workspace persistence:** open tabs, panes, filters and dock layout are restored on launch.

### 6.1 GPU-first presentation

- **Accelerator icon:** an in-house chip glyph, tinted by vendor, with the family as a short badge (e.g. `Hopper`, `Blackwell`, `Ada`). It appears:
  - next to the node name in node tables;
  - in node detail headers;
  - in the cluster rail tooltip.
  
  Spar draws its own icon and does not use vendor logos, to avoid trademark use.
- **Node table:**
  - **Accelerator** and **GPUs** columns are visible by default.
  - A filter chip row: *All nodes · GPU nodes · <family>…*.
  - Sorting by GPUs or family.
- **Resources card** on node and pod detail panels: one table with rows CPU, Memory, Ephemeral storage, Pods (nodes only) and one row per accelerator resource. The columns are Capacity, Allocatable, Requested and Limits, each with a usage bar. The GPU rows are always shown on accelerator nodes, even when nothing requests them.
- **Cluster overview page** (first item in the sidebar):
  - totals for CPU, memory, ephemeral storage and GPUs;
  - a **GPU inventory** table by family and product: nodes, GPUs, allocatable, requested, free;
  - nodes that are NotReady or cordoned are counted separately, so lost capacity is visible.

### 6.2 Multiple live contexts and compare

- **Live set:** the cluster rail allows several clusters to be live at once. Each live cluster shows its health dot and stays connected. ⌘-click adds a cluster to the live set without leaving the current view.
- **Split workspace:** up to **4 panes**, split horizontally or vertically. Each pane has its own cluster, resource type, namespace, filters and selection. Shortcuts: ⌘\ splits, ⌘1–⌘4 focus a pane, ⌘W closes a pane. Every pane shows its cluster name and the cluster's `production` accent.
- **Compare mode:** pick a resource type and 2–4 live clusters.
  - Spar opens either one **merged table** with a Cluster column (§4.8), or synchronised **side-by-side panes**: same type, namespace and search, with filters linked.
  - The merged table falls back to side-by-side automatically when the column definitions differ.
  - A cluster-level compare of the GPU inventory is part of the cluster overview.
- **Object diff across clusters:** select an object in one pane and choose *Compare with…*, then pick the same kind in another live cluster (matched by namespace and name, or picked manually). A Monaco diff of the two YAMLs opens, with `status`, `metadata.managedFields`, `resourceVersion`, `uid`, `creationTimestamp` and `generation` stripped so that only meaningful differences remain.

---

## 7. AI layer (Phase 4)

### 7.1 Providers

```go
type Provider interface {
    Name() string
    Stream(ctx context.Context, req ChatRequest) (<-chan Event, error) // text deltas, tool calls, usage
    Capabilities() Caps // toolUse bool, contextWindow int, local bool
}
```

| Implementation | Covers |
|---|---|
| `anthropic` | Claude (official Go SDK); default model is the current Sonnet, configurable |
| `openaicompat` | OpenAI, Simplismart endpoints, vLLM, LiteLLM, and **Ollama as a preset** |

- `local` in `Caps` is user-declared per provider. Ollama and internal Simplismart endpoints are marked local.
- **Keys:** OS keychain (desktop, via `go-keyring`); env vars or a mounted Secret (server).
- **AI is disabled until a provider is configured.** No telemetry.

### 7.2 Features

1. **Diagnose:** a button on any object and a palette action.
   - The **context builder** collects evidence by priority until the token budget is used up:
     1. status and conditions;
     2. events for the object and its owner chain;
     3. logs (last N lines, plus the previous container on restart);
     4. sanitised spec;
     5. related objects: node conditions, PVC/PV binding, Service endpoints, HPA, PDB, NetworkPolicies that select it.
   - The output is a structured answer (likely cause, evidence, next steps) with object links.
2. **Explain:** explains a YAML document, field or CRD, grounded in the cluster's OpenAPI and CRD schema.
3. **Ask:** natural-language questions across clusters, run as an agent loop with **read-only tools**:
   - `list_resources(cluster, gvr, ns?, selector?, fieldFilter?)`
   - `get_resource(ref)`
   - `get_events(ref | ns)`
   - `get_logs(ref, container?, tail, previous?)`
   - `query_metrics(cluster, promql, range?)`

   Tools read from the informer cache when possible. Answers link to objects.
4. **Suggested fixes:** the model may return a proposed patch, rendered as a diff. Applying it uses the normal write path, including guards and audit. **The model has no write tools.**

### 7.3 Redaction
- **Secret** `data`/`stringData` are removed and only key names kept. `env[].valueFrom.secretKeyRef` shows the reference only.
- Kubeconfig contents and credentials are never in context.
- **Regex redaction** is applied to logs, env values and annotations: bearer tokens, JWTs, AWS access and secret keys, private key blocks, `password|passwd|secret|token|api[_-]?key\s*[=:]`, and connection strings with credentials. Users can add patterns.
- Redaction is unit-tested with golden fixtures (§10).

### 7.4 Policy and transparency
- **Per-cluster `aiPolicy`:**
  - `off`: no AI on this cluster;
  - `local-only`: only providers with `local: true`;
  - `any`: any configured provider.
- A **"show what will be sent" preview** appears before the first request of a session (setting: always / first / never).
- **AI audit entries** record `{ts, user, cluster, provider, model, feature, objectRef, inputTokens, outputTokens}`. Content logging is opt-in.
- The UI shows streaming output, a thread per object tab, token and cost counters, and copyable `kubectl` equivalents for proposed changes.

---

## 8. Server mode and security (Phase 5)

### 8.1 Authentication
- **OIDC** (Keycloak first; any issuer). Session cookie is HttpOnly, Secure, `SameSite=Strict`.
- The WebSocket upgrade validates `Origin` and a CSRF token.
- **Trusted-proxy mode** validates a Cloudflare Access or oauth2-proxy JWT instead (JWKS verification, audience check).
- No local user database.

### 8.2 Authorization
- **Kubernetes RBAC is the source of truth.**
- All writes, exec, logs, port-forward and secret reveals use an **impersonated client**: `Impersonate-User` is the OIDC email, `Impersonate-Group` the OIDC groups claim.
- **Shared cache reads:** before serving a subscription, the hub runs a `SubjectAccessReview` for the user (`list` + `watch` on the GVR in each requested namespace). Results are cached for 60s per (user, cluster, GVR, ns).
  - Allowed cluster-wide: serve.
  - Allowed in some namespaces: serve filtered to those.
  - Otherwise: `403`.
- **AI tools** run with the requesting user's identity and the same SubjectAccessReview checks.

### 8.3 Cluster registry
- **Desktop:** kubeconfig sources (§4.7).
- **Server:** admin-defined in config. Credentials come from a Kubernetes Secret, in-cluster config, or a **Vault path** (e.g. `cluster/ss-inw03-nvcf-cluster`).
- Users never upload kubeconfigs.
- The service account in each target cluster needs `get/list/watch` on cached GVRs plus `impersonate` on users and groups. The Helm chart ships this ClusterRole, and the docs mark it privileged.

### 8.4 Hardened defaults (server)
- Node shell is off by default; it can be enabled per group.
- Port-forward paths are bound to the creating session.
- AI keys exist only on the server. AI calls are rate-limited per user.
- Strict CSP; no third-party assets loaded at runtime.

### 8.5 Audit
- JSON lines on stdout, with user identity, for collection by Loki.

### 8.6 Desktop security
- No listening ports. `~/.spar/` is `0700` and its files `0600`. Keys are in the OS keychain.
- The Wails webview loads only bundled assets, with no remote origins.

### 8.7 Distribution (Phase 6)
- Server: single distroless image plus a Helm chart.
- Desktop: macOS (arm64/amd64, signed and notarised), Linux (AppImage/deb), Windows.
- cosign signatures and SBOMs for all artefacts.

---

## 9. Error handling

| Situation | Behaviour |
|---|---|
| Cluster unreachable | Health is `unreachable`. Views show cached data marked **stale** with a timestamp. Reconnect uses exponential backoff (1s → 60s) |
| Auth expired (401 / exec plugin failure) | `auth-expired`, with a re-authenticate action. Informers pause instead of hammering the API |
| RBAC denied on a GVR | That view shows "no permission" with the missing verb. The cluster is `degraded`, not failed |
| Watch expired (410 Gone) | Handled by the informer relist. The UI receives a `resync` |
| Apply conflict (409) | Three-way view: your edit, current server version, re-apply |
| Session stream error | The session tab shows the error with a retry button. Other sessions are unaffected |
| Slow UI consumer | Queue overflow leads to `resync` (§4.3) |
| AI provider error / timeout | Inline error in the thread with the provider's message. No automatic retry on 4xx |
| Kubeconfig parse error | That source is marked invalid with the parse error. Other sources still load |

All backend errors crossing `core.API` carry a stable `code` (`unreachable`, `forbidden`, `conflict`, `not_found`, `invalid`, `auth_expired`, `internal`) plus a human message.

---

## 10. Testing strategy

| Layer | Tooling | Covers |
|---|---|---|
| Go unit | `testing` + `client-go/dynamic/fake` | Hub filtering, row/column computation, batching, resync, refcount and grace timers, redaction |
| Go integration | **envtest** (real kube-apiserver + etcd) | Informer lifecycle, scope selection with RBAC, 409 conflict flow, SubjectAccessReview filtering (Phase 5), CRD discovery refresh |
| End-to-end | **kind** | Exec, logs, port-forward, node shell, drain (need a kubelet) |
| Performance | envtest + 10k synthetic Pods | First snapshot < 1s; delta batch renders within one frame (16ms); backend RSS < 300 MB |
| Frontend unit | Vitest + Testing Library | Table virtualisation, delta application, palette, transport adapters |
| Frontend E2E | Playwright against the Wails dev server in a browser | Core flows: open cluster → list → detail → edit → logs → shell |
| AI | Golden fixtures | Context builder output and redaction; provider adapters against recorded HTTP |
| CI | GitHub Actions | `go test`, `golangci-lint`, `vitest`, build matrix (macOS/Linux/Windows) |

---

## 11. Phasing

| # | Phase | Contents |
|---|---|---|
| **1** | **Core (desktop)** | Kubeconfig and contexts, health, discovery and columns, informer cache and hub, tables for any GVR, namespace/label/search filters, detail panel (overview, YAML, events), YAML edit with conflict handling, delete, single-pod logs, shell, ⌘K palette, cluster tags (production, read-only), audit log, **GPU-first accelerator display (§4.9, §6.1)**, **multiple live contexts with split panes, compare and cross-cluster diff (§4.10, §6.2)** |
| 2 | Ops | Multi-pod logs, port-forward with reconnect, scale/rollout/CronJob actions, cordon/drain with preview, node shell, debug containers, Helm |
| 3 | Metrics | metrics-server, Prometheus/Mimir (tenant header), DCGM GPU metrics, charts |
| 4 | AI | Providers, context builder, redaction, Diagnose, Explain, Ask, suggested fixes, AI policy |
| 5 | Server mode | WebSocket transport, OIDC / trusted proxy, impersonation + SubjectAccessReview, cluster registry with Vault, Helm chart |
| 6 | Polish | Cross-cluster saved views, extension API, signed releases, auto-update |

Each phase gets its own implementation plan. `core.API` is designed for all phases from Phase 1, so later phases add to it rather than change it.

### 11.1 Phase 1 acceptance criteria

1. Every context in the user's kubeconfig appears with a correct health state, including EKS exec-auth and NetBird-routed contexts.
2. All-namespace Pods on prod-01: first render from a warm cache in **< 1s**, smooth scrolling, live updates without jank.
3. CRDs (NVCF, Cilium, cert-manager) display their `additionalPrinterColumns`.
4. YAML edit and save works; a concurrent change produces the conflict view; delete on a `production` cluster requires typing the name.
5. Logs follow live; the shell works with correct resize.
6. `readOnly` clusters reject every mutation in `core`, which is verified by tests.
7. Closing all views of a GVR stops its informer after the grace period. A debug panel shows the active informer count.
8. Every mutation writes an audit entry.
9. **GPU-first:**
   - On prod-01 and the GPU clusters, the L40S, H100 and B200 nodes show the accelerator icon, family and product (e.g. `L40S · Ada Lovelace`, `H100 80GB · Hopper`, `B200 · Blackwell`), plus `GPUs` as allocatable/capacity.
   - The node and pod Resources cards list GPUs next to CPU, memory and ephemeral storage.
   - The cluster overview shows the GPU inventory by family.
10. **Multiple live contexts:**
    - At least 3 clusters are live at once in split panes, each with independent filters and its own production/read-only guards.
    - Compare mode shows the same resource type across clusters, merged or side by side.
    - The cross-cluster YAML diff of a same-named Deployment works.

---

## 12. Open questions

| # | Question | Decide by |
|---|---|---|
| Q1 | Wails v2 vs v3 (stability at Phase 1 start) | Phase 1 plan |
| Q2 | Exact default AI models per provider | Phase 4 plan |
| Q3 | Extension API shape (Go plugins vs WASM vs frontend-only) | Phase 6 |
| Q4 | Public open-source release later? If so: licence choice and a name/trademark check for "Spar" | Before Phase 6 |
