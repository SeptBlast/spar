# Spar: High-Level Design (HLD)

| | |
|---|---|
| **Status** | Living document. Reflects the code as of commit `daa1c69` (Phase 1, Tasks 1–16 and 24 merged) |
| **Date** | 2026-10-20 |
| **Sources** | [Design spec](../superpowers/specs/2026-10-19-spar-design.md), [ADRs](../adr/README.md), [Phase 1 plan](../superpowers/plans/2026-10-20-phase-1-core-desktop.md), `internal/*` |
| **Interactive version** | [hld.html](hld.html) (standalone page with the main diagrams) |

## Status legend

Every diagram uses the same three classes:

| Class | Meaning |
|---|---|
| **BUILT** | Go code exists in `internal/` today and is covered by unit tests (Phase 1 backend: Tasks 1–16 and 24). |
| **PLANNED** | Specified, not yet written. That covers the desktop adapter and the React UI (Tasks 18–26), and Phases 2–6. |
| **EXTERNAL** | Systems Spar talks to but does not own. |

In Mermaid, BUILT nodes are green with a solid border, PLANNED nodes are dashed grey, and EXTERNAL nodes are blue.

> Gaps between the spec and the code are called out inline as **Note (code)**. This document never presents a planned component as built.

---

## 1. Purpose and scope

Spar is a clean-room Kubernetes IDE (ADR 0001). It aims for parity with Lens, with three things combined that no existing tool has:

1. a Go-owned, shared informer cache that scales to 10k+ objects per cluster (ADR 0003);
2. provider-agnostic AI diagnosis with redaction and read-only tools (ADR 0004, Phase 4);
3. one codebase that runs as a desktop app (Wails) and as an SSO-protected team server (ADR 0002, 0005).

This HLD covers the whole product at component level and the Phase 1 backend at package level. It does not cover the UI's internal component tree or the line-level API signatures. For those, see the plan.

---

## 2. System context (C4 level 1)

```mermaid
flowchart LR
    user(["Infra engineer"])
    team(["Infra team, Phase 5"])

    subgraph spar["Spar"]
        desk["Spar desktop<br/>cmd/spar + Wails"]
        srv["Spar server<br/>cmd/spar-server, Phase 5"]
    end

    kapi[("kube-apiservers<br/>many clusters")]
    execp["Exec credential plugins<br/>aws eks get-token, kubelogin"]
    kcfg[/"kubeconfig files<br/>KUBECONFIG, ~/.kube/config"/]
    home[/"~/.spar<br/>config.yaml, audit.jsonl"/]
    keych["OS keychain"]
    prom["Prometheus / Mimir / DCGM<br/>Phase 3"]
    ai["AI providers<br/>Claude, OpenAI-compatible, Ollama<br/>Phase 4"]
    idp["OIDC / Keycloak<br/>Phase 5"]
    vault["Vault<br/>Phase 5"]

    user --> desk
    team --> srv
    desk -->|"list, watch, CRUD, exec, logs"| kapi
    desk -->|"runs via client-go"| execp
    execp -->|"token"| kapi
    desk -->|"read + fsnotify"| kcfg
    desk -->|"read/write 0700/0600"| home
    desk -.->|"AI keys, Phase 4"| keych
    desk -.-> prom
    desk -.-> ai
    srv -.->|"impersonated client"| kapi
    srv -.-> idp
    srv -.->|"cluster credentials"| vault
    srv -.-> prom
    srv -.-> ai

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    classDef ext fill:#dbeafe,stroke:#1d4ed8,color:#1e3a8a
    class desk planned
    class srv planned
    class kapi,execp,kcfg,home,keych,prom,ai,idp,vault ext
```

- **Spar desktop** is marked PLANNED as a *deliverable*: the backend it embeds is built, but `cmd/spar` and the Wails adapter are Task 18. The backend already talks to kube-apiservers, runs exec plugins through client-go, reads and watches kubeconfig files, and owns `~/.spar`.
- Desktop mode has **no TCP listener** (spec §8.6). Credentials stay in-process.
- The OS keychain holds AI keys only (Phase 4). Kubeconfig credentials are never copied out of the kubeconfig.

---

## 3. Container view (C4 level 2)

```mermaid
flowchart TB
    subgraph ui["React UI: web/, Tasks 18-26"]
        views["Views: rail, sidebar, table, detail,<br/>dock, palette, panes, compare"]
        tr["transport.ts<br/>Transport interface"]
        wt["WailsTransport"]
        wst["WsTransport, Phase 5"]
        views --> tr
        tr --> wt
        tr --> wst
    end

    subgraph adapters["Entry points / adapters"]
        wa["internal/transport/wails<br/>cmd/spar, Task 18"]
        ws["internal/transport/ws<br/>cmd/spar-server, Phase 5"]
    end

    wt -->|"bindings + spar:event"| wa
    wst -->|"JSON-RPC over WebSocket"| ws

    api["core.API<br/>internal/core"]
    wa --> api
    ws --> api

    subgraph be["Backend packages"]
        cl["cluster"]
        ca["cache"]
        st["stream"]
        op["ops"]
        rs["resources"]
        au["audit"]
        cf["config"]
        helm["helm, Phase 2"]
        met["metrics, Phase 3"]
        aipkg["ai, Phase 4"]
    end

    api --> cl
    api --> ca
    api --> st
    api --> op
    api --> rs
    api --> au
    api --> cf
    api -.-> helm
    api -.-> met
    api -.-> aipkg

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    class api,cl,ca,st,op,rs,au,cf built
    class views,tr,wt,wst,wa,ws,helm,met,aipkg planned
```

| Container | Responsibility | Status |
|---|---|---|
| React UI (`web/`) | React 19 + TS + Vite, TanStack Table/Virtual, Monaco, xterm.js, Tailwind + shadcn/ui. Picks its transport at boot; nothing else knows the mode. | PLANNED (Tasks 18–26) |
| Wails adapter (`internal/transport/wails`, `cmd/spar`) | One exported method per `core.API` method. Errors become the JSON of `apierr.Error`. Pushes go out as `runtime.EventsEmit(ctx, "spar:event", ev)`. | PLANNED (Task 18) |
| WS adapter (`internal/transport/ws`, `cmd/spar-server`) | JSON-RPC over WebSocket, HTTP for OIDC callbacks, static assets and `/pf/{id}/`. | PLANNED (Phase 5) |
| `core.API` (`internal/core`) | The only contract with the UI. Wires the packages and enforces guards, audit and secret masking. Transport-agnostic (no Wails or HTTP types). | BUILT |
| Backend packages | See §4. | BUILT (Phase 1 set), PLANNED (helm, metrics, ai) |

**`core.API` as built** (19 methods, `internal/core/api.go`): `ListClusters`, `ConnectCluster`, `SetClusterTags`, `ListResourceTypes`, `Subscribe`, `SubscribeObject`, `Unsubscribe`, `Get`, `Events`, `Apply`, `Delete`, `OpenLogs`, `OpenExec`, `SessionInput`, `SessionResize`, `CloseSession`, `NodeResources`, `ClusterSummary`, `Debug`.

**Push events** (one tagged stream, `event.Event`): `snapshot`, `delta`, `resync`, `object`, `object-deleted` (from `stream`), `cluster-state` (from `cluster` and `core`), `session-data` (from `core`), `session-closed` (from `ops`). Errors travel inside `session-closed.error`; every synchronous error is an `*apierr.Error` with a stable code: `unreachable`, `forbidden`, `conflict`, `not_found`, `invalid`, `auth_expired`, `internal`.

---

## 4. Backend component view (Phase 1, BUILT)

### 4.1 Packages and real import edges

Edges are the non-test imports of `github.com/SeptBlast/spar/internal/*` (verified with grep on `internal/*/*.go`, excluding `_test.go`). There are no import cycles (graphify report).

```mermaid
flowchart TB
    core["core<br/>facade, guards, audit hook,<br/>type cache, summaries"]
    stream["stream<br/>Hub, Query, Row, Coalescer"]
    cache["cache<br/>informer Manager, Scopes, StripTransform"]
    cluster["cluster<br/>kubeconfig, Manager, health, watch"]
    ops["ops<br/>session Registry, logs, exec"]
    resources["resources<br/>discovery, columns, status, accelerator"]
    audit["audit<br/>JSONL FileLogger"]
    config["config<br/>~/.spar/config.yaml"]
    event["event<br/>Event, Emitter"]
    apierr["apierr<br/>Error, Code, FromK8s"]

    core --> stream
    core --> cache
    core --> cluster
    core --> ops
    core --> resources
    core --> audit
    core --> config
    core --> event
    core --> apierr

    stream --> cache
    stream --> resources
    stream --> event
    stream --> apierr

    cache --> cluster
    cache --> resources
    cache --> apierr

    cluster --> config
    cluster --> event
    cluster --> apierr

    ops --> event
    ops --> apierr

    resources --> apierr
    config --> apierr
    event --> apierr

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class core,stream,cache,cluster,ops,resources,audit,config,event,apierr built
```

Notes:
- `stream` does **not** import `cluster`. The hub reaches clusters through two function values injected by `core`: `ColumnSource` and `KubeSource` (a non-blocking `cluster.Manager.Get`).
- `cache` gets connections through a `conns func(id) (*cluster.Conn, bool)` that `core.Bootstrap` binds to `cluster.Manager.Get`, never `Connect`.
- `audit` and `apierr` are leaves.

### 4.2 Responsibilities

| Package | Responsibility | Key types / functions |
|---|---|---|
| `apierr` | Error model crossing `core.API`; maps client-go status errors (401 → `auth_expired`, 403 → `forbidden`, 404 → `not_found`, 409 → `conflict`, …). | `Error{Code, Message}`, `New`, `FromK8s`, `As` |
| `event` | Push envelope and emitter type. | `Event`, `Emitter func(Event)` |
| `config` | `~/.spar` (or `$SPAR_HOME`), dir `0700`, atomic `0600` writes of `config.yaml`: kubeconfig sources and per-cluster `ClusterTags{Production, ReadOnly}`. | `Dir`, `Load`, `Save`, `ClusterTags` |
| `cluster` | Kubeconfig loading (files and folders), fsnotify watch with 300 ms debounce, per-cluster connection (`Conn{REST, Dynamic, Kube, Metadata}`), health states, bounded probe, single-flight connect, exponential backoff. Owns cluster tags at runtime. | `Manager.Connect/Get/List/Tags/SetTags/Reload/Watch/Close`, `State` |
| `resources` | Discovery into `ResourceType`, built-in and CRD (`additionalPrinterColumns`, JSONPath) columns, status classification, accelerator table and detection. | `Discover`, `ColumnsFor`, `ColumnDef`, `NodeAccelerator`, `AcceleratorResources` |
| `cache` | Shared dynamic informers keyed by `(cluster, GVR, namespace)`; ref counting; 60 s idle grace; metadata-only informers for Secrets; strip transform; SSAR scope selection. | `Manager.Acquire`, `Handle.Store/AddHandler/Release`, `Scopes`, `StripTransform` |
| `stream` | Per-subscription event streams over shared informers: filter, rows, 150 ms coalesced deltas, resync on overflow (2,000 keys), object subscriptions. | `Hub.Subscribe/SubscribeObject/Unsubscribe`, `Query`, `Row`, `Coalescer`, `Matcher`, `BuildRow` |
| `ops` | Long-running sessions (ID, input, resize, close, `session-closed`). Log streaming (batches of 50 ms or 500 lines). Exec over WebSocket with SPDY fallback, `/bin/bash` then `/bin/sh`. | `Registry.Start/Input/Resize/Close/CloseAll`, `StreamLogs`, `Exec` |
| `audit` | Append-only JSONL audit log (`~/.spar/audit.jsonl`). | `Entry`, `Logger`, `FileLogger`, `CurrentUser` |
| `core` | Implements `API`. Bootstrap wiring, guards (`readOnly`, `production`), audit recording, Secret masking, per-cluster type cache invalidated by a CRD informer, cross-cluster column check, `NodeResources` and `ClusterSummary`. | `Bootstrap`, `New`, `Core`, `Shutdown` |

### 4.3 Bootstrap wiring (`core.Bootstrap`)

1. Set `KUBE_FEATURE_WatchListClient=true` (unless set) before any client is built. Since Task 27, each informer **opts out of WatchList by default** and syncs with one gzip LIST: watch streams aren't compressed, and on prod-01 WatchList moved 48 MB where LIST moved 6 MB (cold pods went from 24.6s to 4.3s). WatchList stays available through `cache.Options.WatchList`.
2. `config.Dir()` → `config.Load()` → `audit.NewFileLogger(dir/audit.jsonl)`.
3. `cluster.NewManager(cfg, sources, emit)`. Sources come from `config.kubeconfigs`, else `cluster.DefaultSources()`.
4. `cache.NewManager(conns = clusters.Get)`.
5. `core.New(Deps{…})`, which builds `ops.NewRegistry(emit)` and `stream.NewHub(cache, core.columnSource, core.kubeSource, emit)`.
6. Start `clusters.Watch(ctx)` (kubeconfig fsnotify) in a goroutine.
7. Shutdown (idempotent): stop the watcher → `Core.Shutdown(5s)`: close sessions (bounded), cancel the core context, close the hub, release CRD watches, shut down the cache, close the cluster manager → close the audit log.

### 4.4 Lock order (from `internal/core/core.go`)

```mermaid
flowchart LR
    a["clusterTypes.loadMu<br/>per-cluster discovery load"] --> b["cache.Manager.mu"] --> c["cluster.Manager.mu"]
    d["Core.typesMu<br/>leaf"]
    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class a,b,c,d built
```

- Locks are taken **outermost first**: `clusterTypes.loadMu → cache.Manager.mu → cluster.Manager.mu`.
- `cache.Manager` calls its `conns` func while holding its own mutex, so that func must be the non-blocking `cluster.Manager.Get`, **never `Connect`** (which can block for the probe timeout).
- `Core.typesMu` is a leaf: nothing calls into the cache, hub or cluster manager while it is held.
- Cluster tags live in `cluster.Manager` (`Tags`/`SetTags` under `cluster.Manager.mu`). `Core` keeps no config of its own.
- Inside `stream`, `Hub.mu` guards only the subscription map. Each `subscription.mu` guards its coalescer and known-key set, and events are emitted while it is held so a subscription's events stay ordered (emit is non-blocking).

---

## 5. Key sequences

### 5.1 Subscribe → snapshot → batched deltas (BUILT backend; UI side PLANNED)

```mermaid
sequenceDiagram
    autonumber
    participant UI as UI pane, planned
    participant Core as core.Core
    participant CM as cluster.Manager
    participant Hub as stream.Hub
    participant Cache as cache.Manager
    participant K as kube-apiserver

    UI->>Core: Subscribe(Query clusters, gvr, ns, labels, search)
    loop each cluster in Query
        Core->>CM: Get, else Connect
        Core->>Core: typesFor(cluster) discovery cache
        opt 2+ clusters
            Core->>Core: compare header signature
            Note over Core: mismatch returns invalid,<br/>UI falls back to side-by-side
        end
    end
    Core->>Hub: Subscribe(q)
    Hub->>Hub: Matcher(q) builds filter
    loop each cluster
        Hub->>Core: ColumnSource + KubeSource
        Hub->>K: SelfSubjectAccessReview list and watch, cluster-wide
        alt allowed cluster-wide
            Note over Hub: one cluster-wide informer
        else denied
            Hub->>K: SSAR per requested namespace
            Note over Hub: allowed namespaces only,<br/>none or no ns selected gives forbidden
        end
    end
    loop each cluster x scope
        Hub->>Cache: Acquire(cluster, gvr, ns)
        alt informer absent
            Cache->>K: list + watch, StripTransform
        end
        Cache->>Cache: refs++, cancel grace timer
        Cache-->>Hub: Handle after cache sync
        Hub->>Cache: AddHandler(listHandler)
    end
    Hub-->>UI: snapshot columns + rows
    Hub-->>Core: subscription id
    Core-->>UI: id

    loop every 150 ms tick
        K-->>Cache: watch events
        Cache-->>Hub: add, update, delete
        Hub->>Hub: filter, BuildRow, Coalescer keyed by UID
        alt pending keys over 2000
            Hub-->>UI: resync full snapshot
        else changes pending
            Hub-->>UI: delta added, updated, removed
        end
    end

    UI->>Core: Unsubscribe(id)
    Core->>Hub: Unsubscribe
    Hub->>Cache: remove handlers, Release
    Cache->>Cache: refs 0 starts 60 s grace
    Note over Cache: expiry stops the informer,<br/>re-Acquire within grace cancels it
```

Details from the code:
- Coalescer merge rules: Add+Update = Add, Add+Remove = nothing, Update+Remove = Remove, Remove+Add = Update.
- After an overflow, the resync snapshot is built from the store *after* the flush, so it is current. Changes that arrive between the overflow and the flush are dropped.
- Node rows carry `Row.accelerator` (see §7). Secrets are cached as `PartialObjectMetadata` only.
- `SubscribeObject` uses the same `Acquire`, then emits `object` and later `object` / `object-deleted`.
- An `Acquire` that does not sync returns the informer's last watch error (mapped by `FromK8s`), or `unreachable` on timeout.

### 5.2 Apply with conflict (BUILT backend; three-way view PLANNED, Task 20)

```mermaid
sequenceDiagram
    autonumber
    participant UI as YAML editor, planned
    participant Core as core.Core
    participant CM as cluster.Manager
    participant K as kube-apiserver
    participant A as audit.FileLogger

    UI->>Core: Apply(ref, yaml, resourceVersion)
    Note over Core: defer record("apply") runs on every exit
    alt cluster tag readOnly
        Core-->>UI: forbidden
    else resourceVersion empty
        Core-->>UI: invalid
    else YAML malformed or apiVersion, kind, name, ns differ from ref
        Core-->>UI: invalid
    else Secret still holds masked values
        Core-->>UI: invalid, reveal first
    else guards pass
        Core->>CM: Get, else Connect
        Core->>K: PUT object with resourceVersion
        alt 409 Conflict
            K-->>Core: Conflict
            Core-->>UI: conflict
            Note over UI: three-way view, yours, theirs, re-apply
        else 200 OK
            K-->>Core: updated object
            Core-->>UI: Object, managedFields stripped, Secret masked
            Note over UI: no optimistic UI,<br/>table updates from the watch delta
        end
    end
    Core->>A: Entry ts, user, cluster, verb, gvr, ns, name, result, error
```

The guards run first, and the audit entry is written last in a `defer`, so refused attempts are audited too. A failed audit write is logged and never fails the user's action. `Delete` follows the same pattern, with one extra guard: on a `production` cluster, `DeleteOptions.Confirm` must equal the object name, or the call returns `invalid`.

### 5.3 Exec session with bash → sh fallback and resize (BUILT)

```mermaid
sequenceDiagram
    autonumber
    participant UI as Terminal, planned
    participant Core as core.Core
    participant Reg as ops.Registry
    participant Ex as ops.ExecWith
    participant K as kube-apiserver
    participant A as audit

    UI->>Core: OpenExec(cluster, ns, pod, container)
    alt readOnly cluster
        Core-->>UI: forbidden
    else ns or pod missing
        Core-->>UI: invalid
    else ok
        Core->>Reg: Start("exec", run)
        Reg-->>Core: session id
        Core-->>UI: session id
        Reg->>Ex: run in goroutine
        Ex->>K: exec /bin/bash, TTY, WebSocket executor
        Note over Ex,K: SPDY fallback if WebSocket upgrade fails
        alt bash missing and no output yet
            Ex->>K: retry with /bin/sh
            Note over Ex: new stdin pipe and size queue,<br/>last known size replayed
        end
        K-->>Ex: stdout chunks
        Ex-->>UI: session-data
        UI->>Core: SessionInput(id, text)
        Core->>Reg: Input, stdin pipe
        UI->>Core: SessionResize(id, cols, rows)
        Core->>Reg: Resize, TerminalSizeQueue
        UI->>Core: CloseSession(id)
        Reg->>Ex: cancel context
        Reg-->>UI: session-closed, error if any
    end
    Core->>A: record exec, also for refusals
```

- A shell that exits non-zero is a normal end, not an error.
- Opening a shell counts as mutating: `readOnly` refuses it (spec §5.7).
- Log sessions (`OpenLogs`) use the same registry, batch lines every 50 ms or 500 lines, and are not audited.

### 5.4 Cluster connect with bounded probe and backoff (BUILT)

```mermaid
sequenceDiagram
    autonumber
    participant Caller as Core or UI
    participant CM as cluster.Manager
    participant D as dial goroutine
    participant P as exec plugin
    participant K as kube-apiserver

    Caller->>CM: Connect(id)
    alt already Ready
        CM-->>Caller: Conn
    else attempt in flight
        Note over CM: join the single flight
    else new attempt
        CM->>CM: state connecting, emit cluster-state
        CM->>D: dialBounded with 5 s outer timer
        D->>D: RESTConfigFor, dynamic, kube, metadata clients
        D->>P: credentials via client-go
        D->>K: GET /version, probe timeout 5 s
        alt success
            CM->>CM: Ready, reset backoff
        else 401 or 403 or exec plugin failure
            CM->>CM: auth_expired, no auto retry
        else timeout, dial or other error
            CM->>CM: unreachable
            CM->>CM: schedule retry 1 s, 2 s, 4 s up to 60 s
        end
        CM-->>Caller: emit cluster-state, return Conn or apierr
    end
```

- The outer timer exists because exec credential plugins run synchronously inside client-go and ignore contexts. An abandoned dial finishes on its own and its result is discarded.
- Health states in code: `connecting`, `ready`, `degraded`, `unreachable`, `auth_expired`, `disconnected`.
- **Note (code):** `cluster.Manager.MarkDegraded` exists, but no Phase 1 code path calls it yet. RBAC denials currently surface per view as `forbidden`.
- Kubeconfig changes (fsnotify, 300 ms debounce) trigger `Reload`. Unchanged contexts keep their connections, removed ones go to `disconnected`, and a source that fails to parse is flagged `invalid` without affecting the others.

---

## 6. Data safety and guard flow

```mermaid
flowchart TB
    req["core.API call"] --> kind{"Call type"}
    kind -->|"Subscribe / Get / Events"| read["Read path"]
    kind -->|"Apply / Delete / OpenExec"| mut["Mutating path"]
    kind -->|"OpenLogs"| logs["Read session, not audited"]

    read --> sec{"Secret?"}
    sec -->|"cache"| meta["Metadata-only informer<br/>no values cached"]
    sec -->|"Get"| mask{"revealSecret?"}
    mask -->|"no"| masked["data, stringData as ***<br/>last-applied annotation removed"]
    mask -->|"yes"| live["Live GET, values shown,<br/>never cached"]
    read --> strip["managedFields and<br/>last-applied stripped"]

    mut --> ro{"tag readOnly?"}
    ro -->|"yes"| deny["forbidden"]
    ro -->|"no"| prod{"Delete on production?"}
    prod -->|"confirm != name"| inv["invalid, type the name"]
    prod -->|"ok or not delete"| val["Validate: RV, ref match,<br/>no masked Secret values"]
    val --> call["Dynamic client call<br/>or exec session"]
    deny --> aud["audit.jsonl entry"]
    inv --> aud
    call --> aud

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class req,kind,read,mut,logs,sec,meta,mask,masked,live,strip,ro,deny,prod,inv,val,call,aud built
```

| Control | Where enforced | Status |
|---|---|---|
| `readOnly` refuses Apply, Delete and Exec | `core` (not just the UI) | BUILT |
| `production` type-the-name confirmation for Delete | `core` | BUILT (drain, scale-to-0 and Helm uninstall/rollback follow in Phase 2) |
| Red production accent, lock icon | UI | PLANNED (Tasks 18, 20, 26) |
| Audit entry for every mutation and exec, including refusals | `core.record` → `audit.FileLogger` | BUILT |
| Secrets cached as metadata only | `cache.newEntry` (metadata informer) | BUILT |
| Secret values masked unless revealed; masked values cannot be applied | `core.render`, `core.Apply` | BUILT |
| `managedFields` and last-applied stripped | `cache.StripTransform`, `core.render` | BUILT |
| `~/.spar` `0700`, files `0600`, atomic config writes | `config` | BUILT |
| No listening ports, bundled assets only | Wails adapter | PLANNED (Task 18) |
| AI redaction, read-only tools, `aiPolicy` | `ai` | PLANNED (Phase 4) |
| Impersonation + SubjectAccessReview per user | server mode | PLANNED (Phase 5) |

---

## 7. GPU-first data path (spec §4.9, ADR 0006)

```mermaid
flowchart LR
    subgraph node["Node object from the API"]
        lbl["Labels: nvidia.com/gpu.family,<br/>gpu.product, gpu.count, gpu.memory,<br/>amd.com, GKE accelerator labels"]
        ext["Extended resources:<br/>nvidia.com/gpu, mig-*, amd.com/gpu,<br/>gpu.intel.com, habana.ai/gaudi,<br/>google.com/tpu, aws neuron"]
    end

    tbl["AcceleratorResources table<br/>one line per vendor"]
    det["resources.NodeAccelerator<br/>family label, then product table,<br/>then Unknown vendor"]
    acc["Accelerator<br/>vendor, family, product,<br/>memoryMiB, mig, count, allocatable"]
    row["stream Row<br/>row.accelerator on Node rows"]
    cols["Columns: Node Accelerator, GPUs,<br/>Pod GPUs"]
    nr["core.NodeResources<br/>node GET + pods by spec.nodeName"]
    cs["core.ClusterSummary<br/>totals + GPU inventory<br/>by vendor, family, product"]
    icon["UI accelerator icon + family badge<br/>Task 25"]
    card["UI Resources card<br/>Task 25"]
    ov["UI cluster overview, GPU inventory<br/>Task 25"]
    dcgm["DCGM utilisation<br/>Phase 3"]

    ext --> tbl --> det
    lbl --> det
    det --> acc
    acc --> row --> icon
    det --> cols --> row
    acc --> nr --> card
    acc --> cs --> ov
    dcgm -.-> card
    dcgm -.-> ov

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    classDef ext fill:#dbeafe,stroke:#1d4ed8,color:#1e3a8a
    class lbl,ext ext
    class tbl,det,acc,row,cols,nr,cs built
    class icon,card,ov,dcgm planned
```

- **Detection order:** the explicit family label (`nvidia.com/gpu.family`, `amd.com/gpu.family`) → the product label mapped through a built-in table (H100/H200/GH200 → Hopper, B200/GB200 → Blackwell, L40S/L4 → Ada Lovelace, A100 → Ampere, MI300 → CDNA, …) → `Unknown (<vendor>)`.
- **Columns:** Node rows get `Accelerator` (e.g. `H100 80GB · Hopper`) and `GPUs` (`allocatable/capacity`). Pod rows get `GPUs`, the sum of accelerator requests.
- **`NodeResources`:** capacity, allocatable, requested and limits for cpu, memory, ephemeral-storage, pods and each accelerator resource. Requests are summed over non-terminal pods listed with a `spec.nodeName` field selector, not from a cluster-wide pod informer (ADR 0006), so memory stays flat.
- **`ClusterSummary`:** totals, plus `GPUInventoryRow{vendor, family, product, nodes, gpus, allocatable, requested, free, notReady, cordoned}`. `free` ignores NotReady and cordoned nodes. For MIG nodes, `gpus` counts physical GPUs and the other fields count slices.

---

## 8. Multiple live contexts (spec §4.10, §6.2)

```mermaid
flowchart TB
    subgraph uiw["UI workspace, planned Tasks 19, 26"]
        rail["Cluster rail<br/>live set, cmd-click"]
        p1["Pane 1<br/>cluster A, Nodes"]
        p2["Pane 2<br/>cluster B, Nodes"]
        p3["Compare: merged table<br/>or side-by-side"]
        diff["Object diff<br/>normalizeForDiff + Monaco"]
    end

    subgraph core["core + stream, built"]
        sub1["Subscribe A"]
        sub2["Subscribe B"]
        subm["Subscribe clusters A,B<br/>header check, else invalid"]
        get["Get A and Get B"]
    end

    subgraph per["Per-cluster state, built"]
        cA["cluster A: Conn, health, tags"]
        cB["cluster B: Conn, health, tags"]
        iA["informers A, gvr, scope"]
        iB["informers B, gvr, scope"]
    end

    rail --> p1
    rail --> p2
    p1 --> sub1 --> iA --> cA
    p2 --> sub2 --> iB --> cB
    p3 --> subm
    subm --> iA
    subm --> iB
    diff --> get
    get --> cA
    get --> cB

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    class rail,p1,p2,p3,diff planned
    class sub1,sub2,subm,get,cA,cB,iA,iB built
```

- **Backend (BUILT):** one `cluster.Conn` and its own health state per cluster. Informers are keyed by `(cluster, GVR, ns)`, so two panes on the same cluster and GVR share one informer. Guards are looked up per `ref.Cluster`, so `readOnly` and `production` apply per pane automatically.
- **Merged compare (BUILT backend):** a multi-cluster `Query` fans out to an informer per cluster. `core.Subscribe` compares header signatures (namespaced flag and column names) and returns `invalid` if they differ. Rows carry `cluster`.
- **UI (PLANNED, Task 26):** up to 4 panes, linked filters, `useCompare` falling back to side-by-side on `invalid`, and an object diff that strips `status`, `managedFields`, `resourceVersion`, `uid`, `creationTimestamp`, `generation` and `selfLink`. Secrets are compared masked only.
- **Cost:** a live cluster costs only what its open panes subscribe to. Closing the last pane releases its handles, and the 60 s grace applies.

---

## 9. Server-mode deployment (Phase 5, PLANNED)

```mermaid
flowchart LR
    browser(["Team browser"])
    subgraph mgmt["mgmt-cluster"]
        ing["Ingress / Cloudflare Access<br/>or oauth2-proxy"]
        subgraph pod["spar-server Deployment, Helm chart"]
            wsa["WS JSON-RPC adapter<br/>Origin + CSRF checks"]
            oidc["OIDC session<br/>HttpOnly, Secure, SameSite Strict"]
            coreS["core.API<br/>shared informer cache"]
            sar["SubjectAccessReview cache<br/>60 s per user, cluster, gvr, ns"]
            imp["Impersonated clients<br/>Impersonate-User, -Group"]
        end
        sa["ServiceAccount + ClusterRole<br/>get/list/watch + impersonate"]
    end
    kc["Keycloak OIDC"]
    vlt["Vault<br/>cluster/NAME credentials"]
    tgt[("Target clusters")]
    loki["Loki<br/>stdout audit JSONL"]

    browser --> ing --> wsa
    wsa --> oidc
    oidc --> kc
    wsa --> coreS
    coreS --> sar
    sar -->|"SAR as user"| tgt
    coreS -->|"cached reads as SA"| tgt
    coreS --> imp
    imp -->|"writes, exec, logs,<br/>port-forward, secret reveal"| tgt
    coreS -->|"cluster registry"| vlt
    coreS --> loki
    sa -.-> coreS

    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    classDef ext fill:#dbeafe,stroke:#1d4ed8,color:#1e3a8a
    class ing,wsa,oidc,coreS,sar,imp,sa planned
    class kc,vlt,tgt,loki,browser ext
```

- Kubernetes RBAC stays the only authorisation source (ADR 0005). Cached reads run as Spar's service account, filtered per user by `SubjectAccessReview`: serve cluster-wide, filter to the allowed namespaces, or return `403`.
- Clusters are admin-defined, with credentials from a Secret, in-cluster config or Vault (e.g. `cluster/ss-inw03-nvcf-cluster`). Users never upload kubeconfigs.
- Hardened defaults: node shell off, port-forward paths bound to the session, AI keys server-only and rate-limited per user, strict CSP, audit to stdout.
- **Reuse:** today's `cache.Scopes` already performs SelfSubjectAccessReview for the desktop identity. Phase 5 adds a per-user `SubjectAccessReview` in front of the hub.

---

## 10. Phase map

```mermaid
flowchart LR
    subgraph P1["Phase 1: Core desktop"]
        b1["Backend: apierr, event, config,<br/>cluster, resources, cache, stream,<br/>ops, audit, core<br/>Tasks 1-16, 24"]
        t17["envtest + perf<br/>Task 17"]
        u1["Wails adapter + UI<br/>Tasks 18-23, 25, 26"]
    end
    P2["Phase 2: Ops<br/>multi-pod logs, port-forward,<br/>scale, rollout, drain, node shell,<br/>debug containers, helm"]
    P3["Phase 3: Metrics<br/>metrics-server, Prometheus/Mimir,<br/>DCGM, uPlot charts"]
    P4["Phase 4: AI<br/>providers, context builder,<br/>redaction, Diagnose, Explain, Ask"]
    P5["Phase 5: Server mode<br/>WS transport, OIDC, impersonation,<br/>SAR, Vault registry, Helm chart"]
    P6["Phase 6: Polish<br/>saved views, extension API,<br/>signed releases, auto-update"]

    b1 --> t17 --> u1 --> P2 --> P3 --> P4 --> P5 --> P6

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    class b1 built
    class t17,u1,P2,P3,P4,P5,P6 planned
```

| Component | Package / path | Phase | Status |
|---|---|---|---|
| Error model | `internal/apierr` | 1 (Task 1) | BUILT |
| Config, cluster tags | `internal/config` | 1 (Task 2) | BUILT |
| Kubeconfig, connections, health, watch | `internal/cluster` | 1 (Tasks 3–5) | BUILT |
| Discovery, columns, status | `internal/resources` | 1 (Tasks 6–7) | BUILT |
| Informer cache, SSAR scope | `internal/cache` | 1 (Tasks 8–9) | BUILT |
| Query, coalescer, hub | `internal/stream` | 1 (Tasks 10–11) | BUILT |
| Audit log | `internal/audit` | 1 (Task 12) | BUILT |
| Sessions, logs, exec | `internal/ops` | 1 (Tasks 13–15) | BUILT |
| `core.API` facade, guards | `internal/core` | 1 (Task 16) | BUILT |
| Accelerator model, GPU columns, summaries | `internal/resources`, `internal/core` | 1 (Task 24) | BUILT |
| Discovery disk cache `~/.spar/cache/discovery` | `internal/core` | 1 (spec §4.6) | **Note (code):** in-memory only today (CRD-informer invalidated, 30 s TTL when CRDs cannot be watched) |
| envtest suite, 10k-pod benchmark | `test/envtest` | 1 (Task 17) | BUILT |
| Wails adapter, `cmd/spar`, transport, cluster rail | `internal/transport/wails`, `web/` | 1 (Task 18) | PLANNED |
| Sidebar, live table, pane model | `web/` | 1 (Task 19) | PLANNED |
| Detail panel, YAML edit, conflict view, delete guards | `web/` | 1 (Task 20) | PLANNED |
| Logs / terminal dock | `web/` | 1 (Task 21) | PLANNED |
| Palette, keyboard, persistence, theme, debug panel | `web/` | 1 (Task 22) | PLANNED |
| kind e2e, Playwright, CI | `test/e2e`, CI | 1 (Task 23) | PLANNED |
| GPU-first UI | `web/` | 1 (Task 25) | PLANNED |
| Split panes, compare, cross-cluster diff | `web/` | 1 (Task 26) | PLANNED |
| Helm, port-forward, actions, drain, node shell | `internal/helm`, `internal/ops` | 2 | PLANNED |
| metrics-server, Prometheus/Mimir, DCGM | `internal/metrics` | 3 | PLANNED |
| AI providers, context builder, redaction | `internal/ai` | 4 | PLANNED |
| WS transport, OIDC, impersonation, Vault | `internal/transport/ws`, `cmd/spar-server` | 5 | PLANNED |
| Extension API, signed releases, auto-update | n/a | 6 | PLANNED |
