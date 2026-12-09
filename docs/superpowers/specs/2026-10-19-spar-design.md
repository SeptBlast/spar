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
- **Initial sync uses a gzip-compressed LIST, not WatchList streaming** (revised 2026-10-20 after Task 27). kube-apiserver compresses LIST responses but never compresses watch streams. On prod-01, the WatchList initial sync for 5.7k pods sent **48 MB** where a LIST sent **6 MB**, and the cold load fell from 24.6s to 4.3s once LIST was used. WatchList stays available as an opt-in (`cache.Options.WatchList`) for clusters on fast local networks, where apiserver memory matters more than bandwidth.
- **Diagnostics:** every informer start records a `SyncTiming` (SSAR, first list, synced, objects, pages, whether WatchList was used). The last 50 appear in the Debug panel.

### 4.5 Writes

- Apply (edit), delete and actions call the API directly through the dynamic client.
- YAML edits are a `PUT` that includes the original `resourceVersion`. A `409 Conflict` shows a three-way view: yours, theirs, and a re-apply option.
- **No optimistic UI.** The view updates when the watch event arrives. A spinner covers the gap.

### 4.6 Discovery and columns

- Discovery is cached per cluster (memory plus `~/.spar/cache/discovery/<cluster>/`). The disk copy is keyed by the cluster's CRD set (every CRD's uid and resourceVersion), so it is re-read whenever a CRD is added, changed or removed, including while Spar was closed, and at least every 6 hours for aggregated APIs. The memory copy is dropped by the CRD informer.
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
- Container picker. The shell is `/bin/bash`, falling back to `/bin/sh` when bash is missing; "Run command" runs a custom command instead (for images with neither).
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

### 6.3 Cluster catalog and hotbar (added 2026-10-20)

The cluster list is a **tree**, not a flat rail of icons. Lens is the UX reference only; Spar's code and icons are its own (ADR 0001).

- **Groups**
  - **Local kubeconfigs**: one group per kubeconfig file or folder source. Each cluster appears once.
  - **Cloud accounts**: AKS, EKS and GKE. Clusters are discovered through the user's own `az`, `aws` and `gcloud` credentials. This is **Phase 2** and **not paywalled**. Until then the group shows *Connect cloud account…* as disabled.
- **Provider detection** comes from the context's server URL or name, without any cloud call:
  - `arn:aws:eks:` or `*.eks.amazonaws.com` → EKS
  - `gke_` or `*.gke.goog` → GKE
  - `*.azmk8s.io` → AKS
  - otherwise **Generic** (RKE2/k3s/kubeadm)
  
  Each cluster row shows a small provider glyph. Long ARN names are shortened in the middle (`arn:aws:eks:ap-south-1:…/cluster/prod-uat`), and the full name is shown on hover.
- **Cluster avatar:** a Kubernetes-wheel glyph tinted by a stable colour derived from the cluster ID, so the same cluster always has the same colour in every pane. The user can override the colour in Settings.
- **Health dot** on the right, and a **production** red ring or **read-only** lock as before.
- **Expand a cluster** to show its navigation tree (§6.4) inline. Expanding a cluster makes it *live* (§4.10). Collapsing it does not disconnect it.
- **Hotbar:** pin clusters to a compact bar at the top of the tree. Order is set by drag or Alt+←/→. ⌥⌘1–⌥⌘9 jumps to a pinned cluster; ⌘⇧3/4/5 are avoided because macOS reserves them for screenshots. The order is persisted in `~/.spar/config.yaml` under `hotbar:`.
- **Spar never contacts a cluster on its own.** It connects only after an explicit user action: clicking, expanding, a hotbar click or shortcut, or Connect/Retry.
  - Restored panes show a *Connect* placeholder rather than connecting.
  - Contexts whose credentials come from an exec or auth-provider plugin (SSO, browser logins) are never retried in the background.
  - Background reconnect applies only to clusters that were connected in this session and then dropped.
- Search box: filters clusters by name or provider.

### 6.4 Per-cluster navigation tree (added 2026-10-20)

Every expanded cluster has the same top-level navigation. **Entries appear only when their API group exists on the cluster.** Discovery decides, so a cluster without Argo CD has no Argo CD entry.

| Entry | Contents | Phase |
|---|---|---|
| **Overview** | Cluster summary: CPU, Memory, Ephemeral and GPU totals, GPU inventory, NotReady/cordoned nodes, warning events (§6.1) | 1 |
| **Applications** | Workloads grouped by `app.kubernetes.io/part-of` → `app.kubernetes.io/name` (falling back to `app`), with health rolled up | 1 |
| **Nodes** | Node table with the accelerator icon (§6.1) | 1 |
| **Workloads ▸** | Pods, Deployments, DaemonSets, StatefulSets, ReplicaSets, Jobs, CronJobs | 1 |
| **Config ▸** | ConfigMaps, Secrets, ResourceQuotas, LimitRanges, HPAs, PDBs, PriorityClasses, RuntimeClasses, Leases, webhook configurations | 1 |
| **Network ▸** | Services, Endpoints/EndpointSlices, Ingresses, IngressClasses, NetworkPolicies, Gateway API routes when present | 1 |
| **Storage ▸** | PVCs, PVs, StorageClasses, VolumeAttachments, CSI drivers and nodes | 1 |
| **Device Resources ▸** | Dynamic Resource Allocation (`resource.k8s.io`): DeviceClasses, ResourceSlices, ResourceClaims, ResourceClaimTemplates. Shown with GPU vendor and family where the driver publishes them (GPU-first) | 1 |
| **Namespaces** | Namespace table with an all-namespace toggle | 1 |
| **Events** | Cluster-wide events, warnings first | 1 |
| **Helm ▸** | Releases, Charts | 2 |
| **GitOps ▸ Argo CD / Flux** | §6.8 | 2 |
| **Security ▸** | §6.9 | 2 |
| **Access Control ▸** | ServiceAccounts, Roles, RoleBindings, ClusterRoles, ClusterRoleBindings | 1 |
| **Custom Resources ▸** | CRDs grouped by API group, then kind | 1 |
| **Cost** | Per-namespace and per-workload request cost, using a configurable price per CPU, GiB and GPU type | 3 |

- Tree state (which nodes are expanded) is kept per cluster and persisted.
- Selecting an entry opens it in the focused pane.

### 6.5 Workload tables: Pods (added 2026-10-20)

The Pod table shows these columns by default, in this order:

**☐, Name, ⚠, Namespace, CPU, Memory, Containers, Restarts, Controlled By, Node, QoS, Age, Status**

- **⚠** is a warning icon when the pod has a recent Warning event or a failing condition. Hovering it shows the reason.
- **Namespace**, **Controlled By** and **Node** are **links**. They open the target in the same pane and keep the back history.
- **Containers** shows one **circle** per container, in pod-spec order, with init containers first and visually separated.
  - Colours: green = running and ready; amber = running but not ready, or waiting (ContainerCreating, PodInitializing); red = terminated with an error, CrashLoopBackOff or an image pull error; grey = completed or terminated with exit code 0 (init containers that are done).
  - Hovering a circle shows the name, state, reason, exit code and restarts.
  - The circles come from a structured `containers` array on the row (`{name, init, state, ready, reason, exitCode, restarts}`), not from parsing text.
- **QoS** is `status.qosClass` (Guaranteed, Burstable, BestEffort).
- **CPU and Memory** show current usage from **metrics-server** (`metrics.k8s.io`), polled every 30s while the table is visible.
  - The columns are empty when metrics-server is missing, and a one-line notice says so.
  - This basic usage lookup is part of **Phase 1**. Charts and Prometheus history stay in Phase 3.

### 6.6 Pod detail (added 2026-10-20)

The detail panel uses kind-specific renderers. Pod is the first rich one, and Deployment, Node and Service follow the same pattern.

- **Header action bar:**
  - Logs, Shell (Attach in Phase 2), Edit YAML, Delete, Copy name, Copy `kubectl` command.
  - Port-forward, debug container and node shell appear in Phase 2.
  - Guards apply: read-only and production rules disable or confirm these actions.
- **Metrics:** reserved at the top. In Phase 1 it shows current CPU and memory from metrics-server. Phase 3 adds time-range charts (1h/6h/24h/7d) for CPU, memory, network, filesystem and GPU.
- **Properties:**
  - Created, shown as relative time plus absolute time with timezone.
  - Name; Namespace (link).
  - Labels and Annotations: collapsible, with the count shown when collapsed.
  - Controlled By (link); Status (coloured); Node (link); Pod IP; Pod IPs; Service Account (link); QoS Class.
  - Conditions, as chips that are greyed when false.
  - Tolerations and Node Affinities: collapsible, showing counts and rules.
- **Pod Volumes:** grouped by volume type (EmptyDir, ConfigMap, Secret, Projected, DownwardAPI, PVC with link, HostPath, CSI). Each group is collapsible and shows its count.
- **Init Containers** and **Containers**: one section per container, with a status circle next to the name. Each section shows:
  - Status, plus Last Status with reason, exit code, started and finished times.
  - Image.
  - Ports, each with a **Forward…** button. The button is enabled in Phase 2; until then it is disabled with an explanation.
  - Environment: collapsible, with the count. `valueFrom` shows the reference (ConfigMap or Secret key) and never the secret value.
  - Mounts, showing path, source volume and ro/rw.
  - Liveness, Readiness and Startup probes, shown as chips: handler, delay, timeout, period, success and failure thresholds.
  - Command, Arguments, Requests and Limits (including accelerators, §4.9).
  - A per-container metrics slot, filled in Phase 3.
- **Events**, newest first. When there are none it says "No events found".
- Tabs: **Overview | YAML | Events**. The rich renderer is the Overview tab.

### 6.7 Layout, resizing and settings (added 2026-10-20)

- **Resizable everything:**
  - Table columns can be resized by dragging and auto-fit by double-click.
  - Column widths are persisted per resource type, and per pane when panes are linked.
  - The detail panel width and dock height are resizable, with collapse snaps. Sizes are persisted per workspace.
- **Themes:** Light, Dark and System. System follows the OS appearance and updates live when it changes. Both themes meet WCAG AA contrast. The status and accelerator colours have light and dark variants.
- **Settings, in the app** (⌘,):
  - **Spar settings**, which edit `~/.spar/config.yaml`:
    - kubeconfig sources (add or remove a file or folder);
    - per-cluster tags (production, read-only) and colour;
    - hotbar order; theme; informer grace period; log buffer size; metrics poll interval.
    - Settings are validated, applied live, and saved atomically.
  - **Kubeconfig editor:** opens a kubeconfig file from a configured source in Monaco, with YAML schema hints.
    - On save, Spar validates it with `clientcmd`.
    - Spar refuses to save invalid content.
    - It writes atomically, keeping a `.bak` copy of the previous version.
    - The file watcher (§4.7) reloads it.
    - Common actions are also available as buttons: rename context, delete context, set default namespace.
    - Only files under configured sources can be edited.

### 6.8 GitOps: Argo CD and Flux (Phase 2, added 2026-10-20)

Built in, and never paywalled. Views appear when the CRDs exist.

- **Argo CD:**
  - Applications and ApplicationSets, with sync status, health, revision, target cluster/namespace, last sync and operation state.
  - A resource tree for each Application, showing its managed resources and their sync and health.
  - Read-only by default. *Sync* and *Refresh* actions are guarded, audited, and respect the cluster's read-only tag.
- **Flux:** Kustomizations, HelmReleases, GitRepositories, OCIRepositories and HelmRepositories, with Ready condition, revision, last applied time and suspend state. *Reconcile now* and *Suspend/Resume* are guarded and audited.
- **Drift:** objects reported out of sync or not ready are listed with the controller's message.

### 6.9 Security Center (Phase 2, added 2026-10-20)

Built in, and never paywalled.

- **Built-in posture checks.** They run on the informer cache, with no agent installed. Checks include:
  - privileged or root containers, and hostPath, hostNetwork or hostPID;
  - missing resource limits; `latest` image tags; missing probes;
  - Secrets used as env vars; wildcard RBAC; cluster-admin bindings;
  - default ServiceAccount token automount;
  - namespaces without a NetworkPolicy;
  - Pod Security Admission level per namespace.
  
  Each finding has a severity, the object (as a link), why it matters and a suggested fix (shown as a diff, never auto-applied).
- **Vulnerability reports:** if the Trivy Operator CRDs are present (`VulnerabilityReport`, `ConfigAuditReport`, `ExposedSecretReport`, `RbacAssessmentReport`), Spar shows them per workload and per image, with severity counts. Spar does not run scanners itself in Phase 2.
- The Security Center feeds the AI layer (§7): *Explain this finding* and *Suggest fix*.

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
| 2 | Ops | Multi-pod logs, port-forward with reconnect, scale/rollout/CronJob actions, cordon/drain with preview, node shell, debug containers, Helm, **cloud account discovery (AKS/EKS/GKE, §6.3)**, **GitOps: Argo CD and Flux (§6.8)**, **Security Center (§6.9)** |
| 3 | Metrics | Prometheus/Mimir (tenant header), DCGM GPU metrics, charts (pod, container and node), **Cost view (§6.4)**. Basic metrics-server usage moved to Phase 1 (§6.5) |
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
11. **Cluster catalog and navigation** (§6.3, §6.4):
    - The cluster tree groups your kubeconfig contexts by source, shows EKS, GKE and AKS provider glyphs and stable colours, and supports a pinned hotbar.
    - Expanding a cluster shows its navigation tree. Only entries whose APIs exist on that cluster appear, including Device Resources on DRA-enabled clusters.
12. **Pods and Pod detail** (§6.5, §6.6):
    - The Pod table shows container status circles, QoS, links for Controlled By, Node and Namespace, and metrics-server CPU and Memory.
    - Pod detail matches §6.6: properties, volumes, init containers and containers with probes and ports, and events.
13. **Layout and settings** (§6.7):
    - Columns, the detail panel and the dock are resizable, and their sizes persist.
    - Light, Dark and System themes follow the OS.
    - Spar settings and a kubeconfig file can be edited in the app. Invalid kubeconfig content is refused, and a `.bak` copy is kept.

---

## 12. Open questions

| # | Question | Decide by |
|---|---|---|
| Q1 | Wails v2 vs v3 (stability at Phase 1 start) | Phase 1 plan |
| Q2 | Exact default AI models per provider | Phase 4 plan |
| Q3 | Extension API shape (Go plugins vs WASM vs frontend-only) | Phase 6 |
| Q4 | Public open-source release later? If so: licence choice and a name/trademark check for "Spar" | Before Phase 6 |
