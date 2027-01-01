# Spar: High-Level Design (HLD)

| | |
|---|---|
| **Status** | Living document. Reflects `main` at `af247cc` plus the in-progress log-download binding: Phase 1 complete (Tasks 1–33 and 28b) and the Phase 0 security hardening and release pipeline merged. The final review and acceptance walkthrough are still open ([production readiness](../progress/production-readiness.md)) |
| **Date** | 2026-12-28 |
| **Sources** | [Design spec](../superpowers/specs/2026-10-19-spar-design.md), [ADRs](../adr/README.md), [Phase 1 plan](../superpowers/plans/2026-10-20-phase-1-core-desktop.md), [Phase 1 build log](../progress/phase-1.md), [production readiness](../progress/production-readiness.md), `internal/*`, `web/src/**`, `cmd/spar`, `test/*` |
| **Interactive version** | [hld.html](hld.html) (standalone page with the main diagrams) |

## Status legend

Every diagram uses the same classes:

| Class | Meaning |
|---|---|
| **BUILT** | Code exists on the branch today and is covered by tests: Go under `internal/`, `cmd/spar`, `test/`, and the React UI under `web/src/`. |
| **IN PROGRESS** | No component. Phase A (flaky tests, final review, acceptance walkthrough) is open. |
| **PLANNED** | Specified, not yet written: Phases 2–6. |
| **EXTERNAL** | Systems Spar talks to but does not own. |

In Mermaid, BUILT nodes are green with a solid border, IN PROGRESS nodes are amber, PLANNED nodes are dashed grey, and EXTERNAL nodes are blue.

> Gaps between the spec and the code are called out inline as **Note (code)**. Anything that could not be checked in code is marked **unverified**. This document never presents a planned component as built.

---

## 1. Purpose and scope

Spar is a clean-room Kubernetes IDE (ADR 0001). It aims for parity with Lens, with three things combined that no existing tool has:

1. a Go-owned, shared informer cache that scales to 10k+ objects per cluster (ADR 0003);
2. provider-agnostic AI diagnosis with redaction and read-only tools (ADR 0004, Phase 4);
3. one codebase that runs as a desktop app (Wails) and as an SSO-protected team server (ADR 0002, 0005).

Two product rules shape the design as much as the architecture does:

- **GPU-first and multi-context are Phase 1** (ADR 0006).
- **Spar never contacts a cluster, or runs its credential plugin, without an explicit user action** (ADR 0008, §5).

This HLD covers the whole product at component level, and Phase 1 (backend and UI) at package and feature-folder level. It does not cover line-level signatures; for those, see the plan and the code.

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
    execp["Exec / auth-provider plugins<br/>aws eks get-token, kubelogin, SSO"]
    kcfg[/"kubeconfig files<br/>KUBECONFIG, ~/.kube/config"/]
    home[/"~/.spar or SPAR_HOME<br/>config.yaml, audit.jsonl"/]
    msrv["metrics-server<br/>metrics.k8s.io"]
    keych["OS keychain"]
    prom["Prometheus / Mimir / DCGM<br/>Phase 3"]
    ai["AI providers<br/>Claude, OpenAI-compatible, Ollama<br/>Phase 4"]
    idp["OIDC / Keycloak<br/>Phase 5"]
    vault["Vault<br/>Phase 5"]

    user --> desk
    team --> srv
    desk -->|"list, watch, CRUD, exec, logs<br/>only after a user action"| kapi
    desk -->|"runs via client-go,<br/>never retried unattended"| execp
    execp -->|"token or cert"| kapi
    desk -->|"read + fsnotify,<br/>in-app edits with backup"| kcfg
    desk -->|"read/write 0700/0600"| home
    desk -->|"PodMetrics, 30 s poll"| msrv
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
    class desk built
    class srv planned
    class kapi,execp,kcfg,home,msrv,keych,prom,ai,idp,vault ext
```

- **Spar desktop is BUILT** as a deliverable: `cmd/spar` embeds the React bundle (`web` package) and binds `core.API` through `internal/transport/wails`. `make build` produces `Spar.app`; a `vX.Y.Z` tag builds a signed, notarized universal DMG (release stage of `.github/workflows/ci.yml`). Phase 1 is complete (§15).
- Desktop mode has **no TCP listener** (spec §8.6). Credentials stay in-process.
- The kube-apiserver and the credential plugins are contacted only after the user clicks, expands, uses the hotbar, or presses Connect/Retry (§5).
- metrics-server is read through the cluster's aggregated API (`metrics.k8s.io/v1beta1`) by `core.PodMetrics`, `core.NodeMetrics` and `core.ContainerMetrics`; it is not a separate connection.
- The OS keychain holds AI keys only (Phase 4). Kubeconfig credentials are never copied out of the kubeconfig.

---

## 3. Container view (C4 level 2)

```mermaid
flowchart TB
    subgraph ui["React UI: web/src"]
        views["Feature folders: catalog, nav, resources,<br/>details, editor, actions, overview, clusters,<br/>dock, logs, terminal, palette, settings, compare"]
        state["State: zustand stores<br/>clusterStore, panes, rows"]
        tr["transport.ts<br/>Transport interface"]
        wt["WailsTransport"]
        mt["MemoryTransport<br/>plain-browser dev"]
        wst["WsTransport, Phase 5"]
        views --> state
        views --> tr
        state --> tr
        tr --> wt
        tr --> mt
        tr -.-> wst
    end

    subgraph adapters["Entry points / adapters"]
        cmd["cmd/spar<br/>Wails app, embeds web/dist"]
        wa["internal/transport/wails<br/>App: one method per core.API method"]
        ws["internal/transport/ws<br/>cmd/spar-server, Phase 5"]
    end

    wt -->|"bindings + spar:event"| wa
    wst -.->|"JSON-RPC over WebSocket"| ws
    cmd --> wa

    api["core.API<br/>internal/core, 95 methods"]
    wa --> api
    ws -.-> api

    subgraph be["Backend packages: internal/"]
        cl["cluster"]
        ca["cache"]
        st["stream"]
        op["ops"]
        rs["resources"]
        au["audit"]
        cf["config"]
        helm["helm"]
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
    api --> helm
    api -.-> met
    api -.-> aipkg

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    class views,state,tr,wt,mt,cmd,wa,api,cl,ca,st,op,rs,au,cf,helm built
    class wst,ws,met,aipkg planned
```

| Container | Responsibility | Status |
|---|---|---|
| React UI (`web/`) | React 19, TypeScript 7, Vite 8, TanStack Table v9 / Virtual, Monaco (bundled), zustand, Tailwind 4 + shadcn/ui (Radix). Picks its transport at boot (`defaultTransport`): Wails bindings inside the webview, an empty in-memory transport in a plain browser. xterm.js (lazily loaded) for the dock's shells. | BUILT (Phase 1) |
| `cmd/spar` | Wails v2 desktop entry point. Embeds `web/dist`, calls `wailsapp.CoreBootstrap`, disables file drops into the webview, shows `buildinfo.Version` in About; bundle id `dev.spar.Spar`. | BUILT (Task 18) |
| Wails adapter (`internal/transport/wails`) | `App` exposes one method per `core.API` method, plus the desktop-only `SaveTextFile` and the `Startup`/`Shutdown` lifecycle hooks (a test pins this exact set). Recovers panics at the boundary, bounds bound calls to 30 s, turns errors into the JSON of `apierr.Error`, shows the native confirmation dialog, pushes events as `runtime.EventsEmit(ctx, "spar:event", ev)`, drops emits after shutdown. | BUILT (Task 18, Phase 0) |
| `internal/buildinfo` | `Version`, set with `-ldflags` at release ("dev" otherwise). Shown in About and the Debug panel, stamped on audit entries. | BUILT |
| WS adapter (`internal/transport/ws`, `cmd/spar-server`) | JSON-RPC over WebSocket, HTTP for OIDC callbacks, static assets and `/pf/{id}/`. | PLANNED (Phase 5) |
| `core.API` (`internal/core`) | The only contract with the UI. Wires the packages and enforces guards, audit, Secret masking and the no-implicit-contact rule. Transport-agnostic. | BUILT |
| Backend packages | See §4. | BUILT (Phase 1 set, helm, metrics, ai providers, context, redaction, diagnose, explain, ai tools) |

### 3.1 `core.API` as built (`internal/core/api.go`, 98 methods)

| # | Method | Signature (ctx omitted) | Contacts the cluster? | Guards / notes | Since |
|---|---|---|---|---|---|
| 1 | `ListClusters` | `() → []cluster.Info` | no | Info carries state, message, tags, `source`, `provider` | T16, T28 |
| 2 | `ConnectCluster` | `(id) → error` | **yes: the only dial path** | Connects (single-flight, runs the credential plugin, bounded 5 s); audited as `connect` | T16 |
| 3 | `DisconnectCluster` | `(id) → error` | no | Ends the connection: subscriptions get a terminal error, informers and CRD watches stop, sessions close; audited | Phase 1 polish |
| 4 | `SetClusterTags` | `(id, ClusterTags) → error` | no | Persists `production`, `readOnly`, `color`; clearing a guard needs native confirmation; read-only closes shells; audited | T16, T28 |
| 5 | `GetHotbar` | `() → []string` | no | Pinned cluster IDs in order | T28 |
| 6 | `SetHotbar` | `(ids) → error` | no | Replaces and persists the pins; dedupes, keeps unknown IDs, rolls back on save failure | T28 |
| 7 | `ListResourceTypes` | `(clusterID) → []ResourceType` | only if already connected | Served resource types; per-cluster discovery cache, invalidated by a CRD informer | T16 |
| 8 | `Subscribe` | `(stream.Query) → subID` | only if connected | Starts a table subscription; snapshot pushed before the id returns; multi-cluster header check | T16 |
| 9 | `SubscribeObject` | `(ObjectRef) → subID` | only if connected | Detail subscription on one object; access checked first; `object` / `object-deleted` pushes | T16 |
| 10 | `Unsubscribe` | `(id) → error` | no | Ends a subscription; informers released after the grace period | T16 |
| 11 | `Get` | `(ObjectRef, GetOptions) → *Object` | only if connected | One live object as YAML; Secret masked unless `revealSecret` (refused on production; audited, refusals included); managedFields stripped | T16 |
| 12 | `Events` | `(ObjectRef) → []EventItem` | only if connected | Events about an object, newest first, at most 100; object looked up as metadata only | T16 |
| 13 | `Apply` | `(ObjectRef, yaml, resourceVersion) → *Object` | only if connected | Replaces an object; `readOnly` and production Secrets → forbidden; RV required; ref must match; masked values refused; production scale-to-zero confirmed; audited; unfilled `REPLACE_WITH_…` placeholders (workloads and roles) and masked exposed-secret reports refused | T16 |
| 14 | `Delete` | `(ObjectRef, DeleteOptions) → error` | only if connected | Deletes an object; `readOnly` → forbidden; `production` needs `Confirm == name`; audited | T16 |
| 15 | `OpenLogs` | `(ops.LogsRequest) → sessionID` | only if connected | Log stream session; batches of 50 ms or 500 lines; audited as `open-logs` | T16 |
| 16 | `OpenExec` | `(ops.ExecRequest) → sessionID` | only if connected | Interactive shell or command; `readOnly` → forbidden; bash then sh; audited | T16 |
| 17 | `SessionInput` | `(id, data) → error` | no (existing stream) | Sends text to a session's stdin | T16 |
| 18 | `SessionResize` | `(id, cols, rows) → error` | no (existing stream) | Resizes a session's terminal | T16 |
| 19 | `CloseSession` | `(id) → error` | no | Ends a session; `session-closed` follows | T16 |
| 20 | `NodeResources` | `(ObjectRef) → ResourceSummary` | only if connected | Node capacity, requests and limits; pods by `spec.nodeName` field selector, accelerators included | T24 |
| 21 | `PodResources` | `(ObjectRef) → ResourceSummary` | only if connected | A pod's effective requests and limits (scheduler rule plus `spec.overhead`), accelerators included; synced informer via `cache.Manager.Peek`, else a Get. `limitUnbounded` marks a line when a contributing container has no limit | T25 |
| 22 | `ClusterSummary` | `(clusterID) → ClusterSummary` | only if connected | Cluster totals plus GPU inventory | T24 |
| 23 | `PodMetrics` | `(clusterID, namespaces) → map[ns/name]Usage` | only if connected | Current usage per pod; `not_found` when metrics-server is absent, `unreachable` on 503 | T30 |
| 24 | `Debug` | `() → DebugInfo` | no | Version, active informers, subscriptions, sessions, last `SyncTiming` records | T16, T27 |
| 25 | `GetSettings` | `() → Settings` | no | Current settings with defaults filled in, and any `config.yaml` load error | T33 |
| 26 | `SaveSettings` | `(Settings) → error` | no | Validates, writes `config.yaml` and applies live; adding a source or clearing a guard needs native confirmation; audited | T33 |
| 27 | `ListKubeconfigFiles` | `() → []string` | no | Files under the configured sources | T33 |
| 28 | `ReadKubeconfig` | `(path) → string` | no | Content of a configured kubeconfig file; other paths forbidden | T33 |
| 29 | `WriteKubeconfig` | `(path, content) → error` | no | Validates and writes with a backup; new or changed exec/auth-provider users need confirmation; audited | T33 |
| 30 | `RenameContext` | `(path, old, new) → error` | no | Renames a context; tags and hotbar slot follow; audited | T33 |
| 31 | `DeleteContext` | `(path, name) → error` | no | Removes a context (cluster and user entries stay); audited | T33 |
| 32 | `SetContextNamespace` | `(path, name, namespace) → error` | no | Sets or clears a context's default namespace; audited | T33 |
| 33 | `Scale` | `(ObjectRef, replicas, ActionOptions) → error` | only if connected | Scale subresource; `readOnly` → forbidden; production scale to 0 needs `Confirm == name`; audited | C1 |
| 34 | `Rollout` | `(ObjectRef, action, toRevision) → error` | only if connected | `restart` (template annotation), `pause`/`resume` (Deployment), `undo` (ReplicaSet or ControllerRevision, 0 = previous); `readOnly` → forbidden; audited | C1 |
| 35 | `RolloutHistory` | `(ObjectRef) → []RolloutRevision` | only if connected | Revisions with change cause, images, age and the current one; read-only allowed | C1 |
| 36 | `TriggerCronJob` | `(ObjectRef) → jobName` | only if connected | Job from the template, owned by the CronJob, annotated `cronjob.kubernetes.io/instantiate=manual`; audited | C1 |
| 37 | `SuspendCronJob` | `(ObjectRef, suspend) → error` | only if connected | Patches `spec.suspend`; audited | C1 |
| 38 | `Cordon` | `(ObjectRef, unschedulable) → error` | only if connected | Patches `spec.unschedulable`; audited | C1 |
| 39 | `DrainPreview` | `(ObjectRef, DrainOptions) → DrainPlan` | only if connected | Pods to evict and blockers with reasons and PDB names (`k8s.io/kubectl/pkg/drain`); read-only allowed | C1 |
| 40 | `Drain` | `(ObjectRef, DrainOptions) → sessionID` | only if connected | Cordons, then evicts in a `drain` session with progress lines; production needs `Confirm == node name`; cancel leaves the node cordoned; read-only cancels a running drain; audited | C1 |
| 41 | `DeleteMany` | `([]ObjectRef, DeleteOptions) → []DeleteResult` | only if connected | Per-item results, 4 at a time; production needs `delete <count>` per cluster; read-only items refused; one audit entry per item | C1 |
| 42 | `OpenMultiLogs` | `(ops.MultiLogsRequest) → sessionID` | only if connected | Logs of a workload's or selector's pods in one `logs` session; watches for new pods; at most 50 sources; `session-data` names `source` and `sourceState`; read-only allowed; audited as `open-logs` with the selector | C2 |
| 43 | `OpenDebug` | `(ops.DebugRequest) → sessionID` | only if connected | Adds an ephemeral container, waits (2 min) until it runs, attaches a TTY; `readOnly` → forbidden; audited with pod, target and image | C2 |
| 44 | `OpenNodeShell` | `(ObjectRef) → sessionID` | only if connected | Privileged pod in `kube-system` on a Node, attached and deleted with the session; needs the cluster's `nodeShell` tag; `readOnly` → forbidden; orphans of this install (not of another running process, told apart by an `flock` in `~/.spar/instances/`) removed on the next `ConnectCluster`; failed deletes (orphans too) require the pod's UID, are retried, then tried again on the next Ready, and reported as `node-shell-leftover`; audited | C2 |
| 45 | `FrontendReady` | `() → error` | no | Called by each new page: closes the log, shell, debug, node shell and Helm sessions of an earlier one (webview reload) and ends automatic Helm rollbacks | C2 |
| 46 | `StartPortForward` | `(forward.Request) → forward.Forward` | only if connected | Listens on `127.0.0.1` only; Pod, Service, Deployment or StatefulSet; reconnects on the same local port; at most 64; `readOnly` → forbidden; audited | C3 |
| 47 | `StopPortForward` | `(id) → error` | no | Ends a forward and frees its port; audited | C3 |
| 48 | `ListPortForwards` | `() → []forward.Forward` | no | Running and failed forwards, oldest first | C3 |
| 49 | `ListSavedForwards` | `() → []forward.Saved` | no | `~/.spar/forwards.json`, with the current cluster ID of each bound context; starts nothing | C3 |
| 50 | `SaveForward` | `(forward.Request) → forward.Saved` | no | Bound to kubeconfig file and context name; `readOnly` → forbidden; audited | C3 |
| 51 | `DeleteSavedForward` | `(id) → error` | no | Audited | C3 |
| 52 | `StartSavedForward` | `(id) → forward.Forward` | only if connected | As `StartPortForward`, on the bound context; only a user click calls it; audited | C3 |
| 53 | `HelmReleases` | `(cluster, namespace) → []HelmRelease` | only if connected | Latest revision per release; `""` = all namespaces; read-only allowed | C4 |
| 54 | `HelmRelease` | `(cluster, namespace, name, revision) → HelmReleaseDetail` | only if connected | Revision 0 = latest; Secret values in the manifest masked | C4 |
| 55 | `HelmHistory` | `(cluster, namespace, name) → []HelmRevision` | only if connected | Newest first | C4 |
| 56 | `HelmDiffRevisions` | `(cluster, namespace, name, from, to) → HelmDiff` | only if connected | Values, masked manifests and per-object changes | C4 |
| 57 | `HelmUpgradePreview` | `(HelmUpgradeRequest) → HelmPlan` | only if connected | Server-side dry run; mutates nothing; fetches the chart; read-only allowed | C4 |
| 58 | `HelmInstallPreview` | `(HelmInstallRequest) → HelmPlan` | only if connected | As above; `conflict` when the release exists | C4 |
| 59 | `HelmInstall` | `(HelmInstallRequest) → sessionID` | only if connected | `helm` session; `readOnly` → forbidden; production with risks needs `Confirm` = release; audited at start and end | C4 |
| 60 | `HelmUpgrade` | `(HelmUpgradeRequest) → sessionID` | only if connected | As `HelmInstall` | C4 |
| 61 | `HelmRollback` | `(cluster, namespace, name, revision, ActionOptions) → sessionID` | only if connected | `readOnly` → forbidden; production needs `Confirm` = release; audited | C4 |
| 62 | `HelmUninstall` | `(cluster, namespace, name, HelmUninstallOptions) → sessionID` | only if connected | As `HelmRollback`; `KeepHistory` | C4 |
| 63 | `HelmRepos` | `() → []HelmRepo` | no | `~/.spar/helm/repositories.yaml`; passwords are not returned | C4 |
| 64 | `HelmAddRepo` | `(HelmRepoSpec) → error` | no (repository) | HTTP(S) only; downloads the index once to validate; audited | C4 |
| 65 | `HelmRemoveRepo` | `(name) → error` | no | Removes the cached index; audited | C4 |
| 66 | `HelmUpdateRepos` | `(names) → error` | no (repository) | Empty = all; audited | C4 |
| 67 | `HelmSearchCharts` | `(query) → []HelmChartVersion` | no | Cached indexes only; never fetches | C4 |
| 68 | `HelmChartInfo` | `(HelmChartRef) → HelmChartInfo` | no (repository or registry) | Downloads the chart: README, default values, versions | C4 |
| 69 | `ValidateYAML` | `(cluster, yaml) → YAMLValidation` | only if connected | Read-only allowed. Checks the manifest against the cluster's OpenAPI v3 schema (`internal/schema`); GETs only; an unavailable schema is `available: false`, not an error | C8 |
| 70 | `Warnings` | `(cluster, namespaces) → WarningSummary` | only if connected | Read-only allowed. Warning events of the last hour by involved object, from the Events table's informers, scoped by `cache.Scopes` (denied namespaces skipped); `syncing` while a first load takes long | C8 |
| 71 | `SetDataKey` | `(ObjectRef, key, value, resourceVersion) → *Object` | only if connected | Replaces one existing `data` key of a ConfigMap (text) or Secret (base64); stale RV → `conflict`; `readOnly` and production Secrets → forbidden; audited as `apply` with the key, never the value | port |
| 72 | `ArgoSync` | `(ref, ArgoSyncOptions) → error` | only if connected | Sets the Application's `operation`; `readOnly` → forbidden; clears the previous `operationState`; `conflict` while an operation is requested; production prune (not a dry run) needs `Confirm` = name; audited | C5 |
| 73 | `ArgoRefresh` | `(ref, hard) → error` | only if connected | `argocd.argoproj.io/refresh` annotation; `readOnly` → forbidden; audited | C5 |
| 74 | `FluxReconcile` | `(ref, reset) → error` | only if connected | `reconcile.fluxcd.io/requestedAt` annotation (`reset`, HelmRelease only, adds `resetAt`); refuses a suspended object; `readOnly` → forbidden; audited | C5 |
| 75 | `FluxSuspend` | `(ref, suspend) → error` | only if connected | `spec.suspend`; `readOnly` → forbidden; audited | C5 |
| 76 | `GitOpsDrift` | `(cluster) → GitOpsDrift` | only if connected | Lists Applications and Flux objects and returns the drifted ones; kinds that fail to list are reported (auth, unreachable and cancellation fail the read); read-only allowed | C5 |
| 77 | `SecurityPosture` | `(cluster, SecurityQuery) → SecurityPosture` | only if connected | Built-in checks on the informer cache (lists and watches opened by this call); unreadable resources are reported as skipped; read-only allowed | C6 |
| 78 | `SecurityFix` | `(ObjectRef, check) → SecurityFix` | only if connected | Gets the one object; before/after YAML of the suggested change; changes nothing; never a Secret | C6 |
| 79 | `SecurityReports` | `(cluster, namespace) → SecurityReports` | only if connected | Trivy Operator reports with severity counts, listed on demand; empty without the CRDs | C6 |
| 80 | `SecurityReport` | `(ObjectRef) → TrivyReportDetail` | only if connected | One report's findings; an exposed secret's match is never returned | C6 |
| 81 | `CloudScopes` | `(id, provider) → CloudScopeList` | no (runs `aws`, `gcloud` or `az`) | Profiles, projects or subscriptions; audited | C7 |
| 82 | `CloudDiscover` | `(CloudDiscoverRequest) → CloudDiscovery` | no (runs the CLI) | EKS, GKE or AKS clusters of one scope; writes nothing; audited | C7 |
| 83 | `CloudAdd` | `(CloudAddRequest) → CloudAddResult` | no (runs `az` for AKS) | Asks in a native dialog, then writes discovered clusters to `~/.spar/kubeconfigs` and switches on `cloudKubeconfigs`; audited | C7 |
| 84 | `CloudCancel` | `(id) → error` | no | Kills the command of a running call | C7 |
| 85 | `StorageSummary` | `(cluster, namespaces) → StorageSummary` | only if connected | Claims per StorageClass with requested and bound capacity, pool free capacity from `CSIStorageCapacity`, and mounted claims' usage from kubelet `stats/summary` through `nodes/proxy` (at most 8 ready nodes at once, 5 s and 16 MiB each; a refusal or a failing node is reported, not an error; an unauthorized reply stops usage reads until reconnect); read-only allowed | port |
| 86 | `NodeMetrics` | `(clusterID) → map[node]Usage` | only if connected | Current usage per node from metrics-server; same errors as `PodMetrics` | M1 |
| 87 | `ContainerMetrics` | `(ObjectRef) → map[container]Usage` | only if connected | One pod's usage per container; empty until sampled; same errors as `PodMetrics` | M1 |
| 88 | `MetricsSource` | `(cluster) → MetricsSourceStatus` | only if connected (a direct URL is contacted too) | Resolves the Prometheus source (detection once per connection) and probes `vector(1)`; a refusal is a `problem`, never `auth_expired`; describes `url` and `off` sources of an unconnected cluster without contact; read-only allowed | M2 |
| 89 | `TestMetricsSource` | `(cluster, MetricsSource, secret) → MetricsSourceStatus` | as above; a `url` source needs no connection | Unsaved settings; the secret is not stored; the saved one is used only for the same origin | M2 |
| 90 | `SetMetricsSecret` | `(cluster, secret, MetricsSecretTarget) → error` | no | Keychain only, bound to the saved URL's origin; `conflict` unless the ID still has the expected file, context and URL origin; `""` deletes; audited as `set-metrics-secret` without the value; read-only allowed | M2 |
| 91 | `CostSummary` | `(cluster, namespaces) → CostSummary` | only if connected | Requests of non-terminal pods priced from the cluster's `clusters.<id>.costs`, which replaces the default `costs` entirely, else `costs`; `source` says which (GPUs by node product, family, then `default`), per namespace and top-level owner (the controller of a ReplicaSet or Job, so ReplicaSet→Deployment and Job→CronJob; static pods are bare pods), from running informers or one paged list per kind; reads nothing when no price is set; refused namespaces and ReplicaSet, Job or Node lists are reported in `notices`; out-of-range or case-duplicate prices are `invalid`; read-only allowed | M5 |
| 92 | `QueryMetrics` | `(MetricsQuery) → MetricsSeries` | only if connected | One chart of a pod, container or node over 1h/6h/24h/7d from a fixed PromQL template, every series on the full step grid with null gaps (`basis` says whether a node chart is the root cgroup or the sum of its containers; `note` says why a chart is left out: node network without the root cgroup); `invalid` for an unknown range or target and panel, `not_found` with the source's problem when there is none; read-only allowed | M3 |
| 93 | `GPUMetrics` | `(cluster, node) → GPUMetricsResult` | only if connected | The DCGM exporter's GPUs of a node, or of the cluster with no node, joined from instant queries of fixed templates (both the pre-4.9.0 and 4.9.0 field names); DCGM presence is asked once per connection (an absence for 5 min); `not_found` with the source's problem when there is none; read-only allowed | M4 |
| 94 | `SetAIKey` | `(provider, key, origin) → error` | no | Keychain only (service `dev.spar.ai`), bound to the saved provider URL's origin, `conflict` when it is not `origin`; `""` deletes; audited as `set-ai-key` without the value; read-only allowed | A1 |
| 95 | `TestAIProvider` | `(provider) → AIProviderStatus` | no (asks the provider) | One small request with one tool; a failure is `problem`; records `toolUse` in `config.yaml`; audited as `test-ai-provider`; read-only allowed | A1 |
| 96 | `PreviewAI` | `(AIRequest) → AIPreview` | only if connected | The exact redacted request and its provider; sends nothing; `forbidden` by the cluster's `aiPolicy`; read-only allowed | A3 |
| 97 | `StartAI` | `(AIRequest) → sessionID` | only if connected | Sends it as an `ai` session streamed as `session-data`; `forbidden` by `aiPolicy`, `invalid` with no provider; one `ai` audit entry per model request; read-only allowed | A3 |
| 98 | `CancelAIPreview` | `(token) → error` | no | Stops the running `PreviewAI` that named `cancelToken`, and its reads; an unknown token is not an error, and a cancel that arrives before its preview still stops it (64 remembered, 1 minute); a page reload cancels them all; read-only allowed | A3 |

**Transport-only binding:** `App.SaveTextFile(defaultName, content) → (saved, error)` (`internal/transport/wails/app.go`) is not part of `core.API`. It asks for a path with the native save dialog and writes the file atomically with mode `0600` (used by log download, since the webview cannot download files). The default name is sanitized, content is capped at 256 MiB, and the call has no timeout because it waits for the user.

"Only if connected" means the method calls `core.conn`, which uses the non-blocking `cluster.Manager.Get`. For a known cluster that is not connected it returns `unreachable` "cluster %q is not connected; connect it first"; for an unknown ID, `not_found`. It never dials (§5). `PodMetrics` keys its map by `namespace/name`.

**Push events** (one tagged stream, `event.Event`): `snapshot`, `delta`, `resync`, `object`, `object-deleted`, `error` (terminal, ends one subscription; added in Task 28b) from `stream`; `cluster-state` from `cluster` and `core`; `session-data`, `port-forward` (a forward's new state), `config-error` and `node-shell-leftover` from `core`; `session-closed` from `ops`. Every synchronous error is an `*apierr.Error` with a stable code: `unreachable`, `forbidden`, `conflict`, `not_found`, `invalid`, `auth_expired`, `internal`.

---

## 4. Backend component view (Phase 1, BUILT)

### 4.1 Packages and real import edges

Edges are the non-test imports of `github.com/SeptBlast/spar/...` in `internal/*/*.go`, `internal/transport/wails/app.go` and `cmd/spar/main.go`, checked with grep at `af247cc`. There are no import cycles.

```mermaid
flowchart TB
    cmd["cmd/spar<br/>main, embeds web"]
    wails["transport/wails<br/>App, CoreBootstrap"]
    core["core<br/>facade, guards, audit hook,<br/>type cache, summaries, PodMetrics"]
    stream["stream<br/>Hub, Query, Row, Coalescer,<br/>DropCluster"]
    cache["cache<br/>informer Manager, Scopes,<br/>StripTransform, SyncTiming"]
    cluster["cluster<br/>kubeconfig, Manager, health,<br/>provider, watch, MarkAuthExpired"]
    ops["ops<br/>session Registry, logs, exec, attach"]
    resources["resources<br/>discovery, columns, status,<br/>accelerator, pod"]
    audit["audit<br/>JSONL FileLogger"]
    config["config<br/>config.yaml, tags, hotbar"]
    event["event<br/>Event, Emitter"]
    apierr["apierr<br/>Error, Code, FromK8s"]
    buildinfo["buildinfo<br/>Version"]
    helm["helm<br/>Helm v4 SDK wrapper,<br/>repositories, manifest diff"]
    security["security<br/>posture checks, fixes,<br/>Trivy reports"]
    cloud["cloud<br/>aws, gcloud, az discovery,<br/>managed kubeconfigs"]
    metrics["metrics<br/>Prometheus client, detection,<br/>Keychain secrets"]

    core --> helm
    core --> security
    core --> cloud
    core --> metrics
    metrics --> config
    security --> resources
    security --> stream

    cmd --> wails
    cmd --> buildinfo
    core --> buildinfo
    wails --> core
    wails --> stream
    wails --> cluster
    wails --> ops
    wails --> resources
    wails --> config
    wails --> event

    core --> stream
    core --> cache
    core --> cluster
    core --> ops
    core --> resources
    core --> audit
    core --> config
    core --> event

    stream --> cache
    stream --> cluster
    stream --> resources
    stream --> event

    cache --> cluster
    cache --> resources

    cloud --> cluster

    core --> ai
    ai --> config
    cluster --> config
    cluster --> event

    ops --> event

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class cmd,wails,core,stream,cache,cluster,ops,resources,audit,config,event,apierr,buildinfo,helm,cloud,metrics,ai built
```

Notes:
- `apierr` is imported by every package except `audit` and `buildinfo` (and `cmd/spar`); those edges are left out of the diagram for readability. `audit`, `buildinfo` and `apierr` are leaves.
- `stream` imports `cluster` (as `clusterpkg`) only for the `*cluster.Conn` type in `Hub.DropCluster(cluster, conn, err)`. The hub reaches clusters through two function values injected by `core`: `ColumnSource` and `KubeSource` (a non-blocking `cluster.Manager.Get`).
- `cache` gets connections through `conns func(id) (*cluster.Conn, bool)`, which `core.Bootstrap` binds to `cluster.Manager.Get`, never `Connect`.
- `cmd/spar` also imports the `web` package (the embedded `dist` assets).

### 4.2 Responsibilities

| Package | Responsibility | Key types / functions |
|---|---|---|
| `apierr` | Error model crossing `core.API`; maps client-go status errors (401 → `auth_expired`, 403 → `forbidden`, 404 → `not_found`, 409 → `conflict`, …). | `Error{Code, Message}`, `New`, `FromK8s`, `As` |
| `event` | Push envelope and emitter type. Fields that would reference later packages are `any`. | `Event`, `Emitter func(Event)` |
| `config` | `~/.spar` (or `$SPAR_HOME`), dir tightened to `0700`, atomic `0600` writes of `config.yaml`: kubeconfig sources, per-cluster `ClusterTags{Production, ReadOnly, Color, File, Context, Metrics}`, `Hotbar`, informer grace, log buffer and metrics poll settings. | `Dir`, `Load`, `Save`, `Clone`, `ClusterTags` |
| `cluster` | Kubeconfig loading (files and folders), fsnotify watch with 300 ms debounce, per-cluster connection (`Conn{REST, Dynamic, Kube, Metadata, ExecAuth}`), health states, bounded probe, single-flight connect, gated retry, provider detection, tags bound to (file, context) and hotbar, disconnect, auth-expiry marking with disconnect hooks, guarded kubeconfig editing with backups. | `Manager.Connect/Disconnect/Get/Has/List/Tags/SetTags/Hotbar/SetHotbar/UpdateConfig/MarkAuthExpired/MarkDegraded/OnDisconnect/Reload/SetSources/Watch/ReadKubeconfig/WriteKubeconfig/RenameContext/DeleteContext/SetContextNamespace/Close`, `IsAuthError`, `DetectProviderFor`, `State` |
| `cloud` | EKS, GKE and AKS discovery through the user's `aws`, `gcloud` and `az`: direct exec (no shell), time and output limits, process-group kill, redacted errors, identifier validation; vendor-style kubeconfig entries with exec plugins in `~/.spar/kubeconfigs` (`0600`), merged without removing anything. Runs only on a `Cloud*` call. | `Client.Scopes/Discover/Credentials`, `Load`, `Put`, `Changes`, `SameCluster`, `Gone`, `StateOf` |
| `resources` | Discovery into `ResourceType` and category (incl. `Device Resources` for `resource.k8s.io`, Gateway API under Network), built-in and CRD (`additionalPrinterColumns`, JSONPath) columns, status classification, accelerator table and detection, Pod container states, owner links and warnings. | `Discover`, `Category`, `ColumnsFor`, `NodeAccelerator`, `AcceleratorResources`, `PodContainers`, `ControllerOwner`, `PodWarning`, `PodNotReadySince` |
| `cache` | Shared dynamic informers keyed by `(cluster, GVR, namespace)`; ref counting; idle grace (60 s default, configurable); metadata-only informers for Secrets; strip transform; SSAR scope selection; gzip-LIST initial sync (WatchList opt-in); cold-start timing; entries built on a replaced connection are rebuilt; RBAC refusal fails `Acquire` promptly; auth-error stop of a connection's informers. | `Manager.Acquire/Peek/SetGrace/StopCluster/Timings/ActiveCount/Shutdown`, `Handle.Store/AddHandler/Release/Conn`, `Options{Grace, WatchList, OnAuthError, OnForbidden}`, `Scopes`, `StripTransform`, `SyncTiming`, `WithSSAR` |
| `stream` | Per-subscription event streams over shared informers: filter, rows, 150 ms coalesced deltas, resync on overflow (2,000 keys), object subscriptions, terminal `error` on cluster drop. Rows carry `accelerator`, `containers`, `owner`, `warning`, `notReadySince`. | `Hub.Subscribe/SubscribeObject/Unsubscribe/DropCluster/Count/Close`, `Query`, `Row`, `Coalescer`, `Matcher`, `BuildRow` |
| `forward` | Port-forwards: a `127.0.0.1` listener per forward and one upstream connection to the backing pod (SPDY over WebSocket, SPDY fallback). Service → pod and port through EndpointSlices; the backend is re-checked every 3 s and after a failed connection, and reconnected with backoff (0.5 to 10 s; a waiting local connection cuts it short). A stream that does not open within 10 s retires the upstream if it still moves bytes (new connections get another; existing streams finish on the old one), else closes its socket. Upgrade refusals are typed (401, 403, 404); 403 ends the forward. An exec-plugin cluster that stays unreachable is not retried: by the informer cache's outage rule (`cache.Outage`), failed resolves mark it unreachable and failed dials end the forward (ADR 0008). Saved forwards file. | `Manager.Start/Stop/StopCluster/List/Close`, `Resolve`, `Dial`, `Store` |
| `ops` | Long-running sessions (at most 64; input, resize, close, `session-closed`). Log streaming (batches of 50 ms, 500 lines or 1 MiB; lines capped at 64 KiB). Exec over WebSocket with SPDY fallback, `/bin/bash` then `/bin/sh`, or a given command. Attach for debug containers and node shells. Multi-pod log merging over a pod watch (at most 50 sources). | `Registry.Start/Input/Resize/Close/CloseCluster/CloseAll`, `StreamLogs`, `Exec` |
| `audit` | JSONL audit log (`~/.spar/audit.jsonl`, `0600`), rotated at 10 MiB with 5 rotated files. | `Entry`, `Logger`, `FileLogger`, `CurrentUser` |
| `core` | Implements `API`. Bootstrap wiring, guards (`readOnly`, `production`, native confirmation), audit recording, Secret masking, no-dial `conn`, per-cluster type cache invalidated by a CRD informer (with an epoch guard) and a discovery disk cache, cross-cluster column check, resource summaries, `PodMetrics`, settings and kubeconfig editing, disconnect hook `dropCluster`. | `Bootstrap`, `New`, `Core`, `Options`, `Deps`, `Shutdown` |
| `metrics` | Prometheus query client, through the API server's service proxy or a direct URL (15 s, 8 MiB, 50 series, instant GPU joins uncapped in series, no redirects); detection of the Prometheus Service; the fixed chart templates; Keychain store of direct URL credentials (ADR 0010). | `Client`, `NewService`, `NewURL`, `Detect`, `PromQL`, `Validate`, `SecretStore`, `NewKeychain` |
| `ai` | Model providers: one `Provider` interface over `anthropic-sdk-go` (Claude) and `openai-go` Chat Completions (OpenAI-compatible, Ollama); streams text, tool calls and usage; no retries, no redirects, nothing from the environment; Keychain store of API keys. Nothing is sent unless `Stream` is called. It also builds and redacts the Diagnose and Explain context, and holds the five read-only tools of Ask and the agent loop. | `Provider`, `New`, `Validate`, `KeyStore`, `NewKeychain` |
| `schema` | Checks a manifest against an OpenAPI v3 document and reports problems by line: unknown fields, wrong types, missing required fields. No cluster access; core fetches the document. | `ParseDocument`, `ParseManifest`, `Validate`, `Marker` |
| `buildinfo` | Release version set at link time. | `Version` |
| `transport/wails` | Wails binding `App`; `CoreBootstrap`; native confirm and save dialogs; 30 s call timeout; panic recovery; JSON error contract; event emit. | `App`, `CoreBootstrap` |

### 4.3 Bootstrap wiring (`core.Bootstrap`)

1. Set `KUBE_FEATURE_WatchListClient=true` (unless set) before any client is built. Since Task 27 this is harmless: every informer that `cache` builds **opts out of WatchList by default** and syncs with one gzip LIST (§6).
2. `config.Dir()` → `loadConfig` → `audit.NewFileLogger(dir/audit.jsonl)`. A `config.yaml` that does not parse is copied to `config.yaml.invalid-<timestamp>-*`, defaults are used, and a `config-error` event and `Settings.ConfigError` say so.
3. `cluster.NewManager(cfg, sources, emit, ManagerOptions{})`. Sources come from `config.kubeconfigs`, else `cluster.DefaultSources()`.
4. `cache.NewManager(conns = clusters.Get, Options{Grace, OnAuthError: clusters.MarkAuthExpired, OnForbidden: clusters.MarkDegraded})`.
5. `core.New(Deps{…, Sessions: ops.NewRegistry(emit), Confirm: opts.Confirm})`, which builds `stream.NewHub(cache, core.columnSource, core.kubeSource, emit, …)` and registers `clusters.OnDisconnect(core.dropCluster)`.
6. Start `clusters.Watch(ctx)` (kubeconfig fsnotify) in a goroutine.
7. **No cluster is connected.** Bootstrap never dials; the UI starts with every cluster `disconnected` (§5).
8. Shutdown (idempotent): stop the watcher → `Core.Shutdown(5s)`: close sessions (bounded), cancel the core context, close the hub, release CRD watches, shut down the cache, close the cluster manager → close the audit log.

### 4.4 Lock order (from `internal/core/core.go`)

```mermaid
flowchart LR
    a["clusterTypes.loadMu<br/>per-cluster discovery load"] --> b["cache.Manager.mu"] --> c["cluster.Manager.mu"]
    d["Core.typesMu<br/>leaf"]
    e["Core.metricsMu<br/>leaf"]
    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class a,b,c,d,e built
```

- Locks are taken **outermost first**: `clusterTypes.loadMu → cache.Manager.mu → cluster.Manager.mu`.
- `cache.Manager` calls its `conns` func while holding its own mutex, so that func must be the non-blocking `cluster.Manager.Get`, **never `Connect`** (which can block for the probe timeout).
- `cluster.Manager.MarkAuthExpired` runs its `OnDisconnect` hooks (which call the hub and the cache) **after releasing** `cluster.Manager.mu`, so the order is never inverted.
- `Core.typesMu` and `Core.metricsMu` are leaves: nothing calls into the cache, hub or cluster manager while either is held.
- `cluster.Manager.editMu` serialises kubeconfig edits and is taken before `cluster.Manager.mu`. `Core.saveMu` serialises `SaveSettings` and `SetClusterTags`; it is held across confirmation dialogs and never taken by a disconnect hook.
- Cluster tags and the hotbar live in `cluster.Manager` (under `cluster.Manager.mu`). `Core` keeps no config of its own.
- Inside `stream`, `Hub.mu` guards only the subscription map. Each `subscription.mu` guards its coalescer and known-key set, and events are emitted while it is held so a subscription's events stay ordered (emit is non-blocking).

---

## 5. Connection lifecycle and the no-implicit-contact rule (BUILT, Tasks 4, 28, 28b; ADR 0008)

**Rule (spec §6.3, ADR 0008): Spar never contacts a cluster, nor runs its exec or auth-provider credential plugin, without an explicit user action.** Explicit actions are: clicking or expanding a cluster in the catalog tree, a hotbar click or the ⌥⌘1–9 chord, and the Connect / Retry buttons. It came from a Task 28 incident: during `make dev`, background retries and implicit connects caused a Nebius context's exec plugin to open an SSO browser login that nobody asked for.

How the code enforces it:

| Mechanism | Where | What it does |
|---|---|---|
| One dial path | `core.ConnectCluster` → `cluster.Manager.Connect` | Every other `core.API` method uses `core.conn`, which only calls `Manager.Get` and returns `unreachable` "not connected; connect it first". `TestClusterCallsNeverDialImplicitly` calls ten methods on a never-connected cluster and asserts zero dials. |
| Bootstrap does not connect | `core.Bootstrap` | All clusters start `disconnected`. |
| Gated background retry | `entry.autoRetryLocked` | A retry is scheduled only when the state is `unreachable`, the cluster was `ready` earlier in this process (`everReady`), and the context is **not** `ExecAuth` (exec or auth-provider user). A first connect that fails is never retried. |
| Exec timeout = auth | `classifyFor` | For an `ExecAuth` context, a dial that hits the 5 s bound is classified `auth_expired`, not `unreachable`, so it is not retried. |
| 401 mid-session | `cache` watch-error handler → `cluster.IsAuthError` → `Manager.MarkAuthExpired` | Stops all informers built on that connection, drops the `Conn`, sets `auth_expired`, emits `cluster-state`, and runs the disconnect hooks. 403 is **not** an auth error: it stays a per-GVR `forbidden`. Exec-plugin errors in both token and client-cert mode count as auth errors. |
| Atomic stale-conn guard | `MarkAuthExpired(id, conn, msg)`, `StopCluster(id, conn)`, `Hub.DropCluster(cluster, conn, err)` | Each acts only if `conn` is still the current connection, compared under the manager lock. A late 401 from a replaced connection cannot expire a fresh reconnect. |
| Clean reconnect and reload | `core.dropCluster` hook | Runs for a 401, a kubeconfig reload that replaces or removes a connected context, and a reconnect that replaces a connection: `sessions.CloseCluster`, `hub.DropCluster` (terminal `error` to each affected subscription), `cache.StopCluster`, `releaseCRDWatchesFor` (with a `clusterTypes.epoch` check so a CRD handle acquired during the drop is released), `forgetMetrics`. |
| User disconnect | `core.DisconnectCluster` | Same cleanup without the hook; subscriptions end with `unreachable` "disconnected". |
| UI gate | `isUsable` in `features/clusters/clusterStore.ts` | Cluster-scoped hooks (`useSubscription`, `useObjectSubscription`, `EventsTab`, NavTree discovery, the metrics hooks) call the backend only when the cluster is live **and** `ready` or `degraded`. Otherwise the pane renders `ConnectPlaceholder` with the last error and a **Connect &lt;cluster&gt;** button (the reconnect action). |
| Restored panes | `Workspace.PaneView`, `state/workspace.ts` | Panes persist across launches but clusters are not reconnected; a pane whose cluster is not usable shows the Connect placeholder. Dock tabs return as Reconnect placeholders. |
| Explicit activations only | `clusterStore.activation`, `usePanesFollowCatalog` | Panes move to a cluster only on `activate()` (catalog, hotbar, chord), never because a background `connect()` finished. |

### 5.1 Sequence: explicit connect, then a 401 mid-session

```mermaid
sequenceDiagram
    autonumber
    actor U as User
    participant UI as UI catalog and pane
    participant Core as core.Core
    participant CM as cluster.Manager
    participant P as credential plugin
    participant K as kube-apiserver
    participant Cache as cache.Manager
    participant Hub as stream.Hub

    Note over UI,CM: App start: every cluster is disconnected, nothing is dialled
    U->>UI: click or expand cluster, hotbar, chord, or Connect
    UI->>Core: ConnectCluster(id)
    Core->>CM: Connect(id), single flight
    CM-->>UI: cluster-state connecting
    CM->>P: build clients, client-go runs plugin
    P-->>CM: token or client cert
    CM->>K: GET /version, bounded 5 s
    K-->>CM: 200
    CM-->>UI: cluster-state ready
    UI->>Core: ListResourceTypes, Subscribe, PodMetrics
    Note over UI: allowed only while isUsable is true
    Core->>Hub: Subscribe(q)
    Hub->>Cache: Acquire(cluster, gvr, ns)
    Cache->>K: LIST rv=0 gzip, then WATCH

    Note over K: later, the token expires
    K-->>Cache: 401 on WATCH or re-LIST
    Note over Cache,P: client-go re-ran the plugin once inside RoundTrip,<br/>the documented residual
    Cache->>Cache: IsAuthError, StopCluster(id, conn)
    Cache->>CM: OnAuthError, MarkAuthExpired(id, conn, msg)
    alt conn is still current
        CM->>CM: state auth_expired, drop Conn, cancel retry timer
        CM-->>UI: cluster-state auth_expired
        CM->>Core: OnDisconnect hook dropCluster(id, conn)
        Core->>Core: close the cluster's log and shell sessions
        Core->>Hub: DropCluster, terminal error auth_expired per subscription
        Core->>Cache: StopCluster(id, conn)
        Core->>Core: release CRD watch, forget metrics cache
        UI->>UI: isUsable false, pane shows Connect placeholder
    else stale conn from before a reconnect
        CM->>CM: no-op
    end
    Note over UI,K: nothing contacts the cluster again until the user clicks Connect
    U->>UI: Connect
    UI->>Core: ConnectCluster(id)
```

### 5.2 Health states and retry

```mermaid
stateDiagram-v2
    [*] --> disconnected: bootstrap or kubeconfig reload
    disconnected --> connecting: user action, ConnectCluster
    connecting --> ready: probe ok
    connecting --> unreachable: timeout or dial error
    connecting --> auth_expired: 401, exec plugin error, exec timeout
    ready --> degraded: MarkDegraded on an informer 403 (RBAC)
    ready --> auth_expired: 401 mid-session, MarkAuthExpired
    degraded --> auth_expired: 401 mid-session
    unreachable --> connecting: user Retry
    unreachable --> connecting: auto retry only if everReady and not ExecAuth
    auth_expired --> connecting: user Connect only
    ready --> disconnected: user Disconnect, or context changed or removed
    degraded --> disconnected: user Disconnect, or context changed or removed
```

- Backoff for the gated auto retry: 1 s, 2 s, 4 s … up to 60 s. Retries are only scheduled for token or client-cert contexts that were `ready` earlier in this process.
- **Note (code):** an informer refused with 403 marks the cluster degraded (`cache.Options.OnForbidden` calls `MarkDegraded` while that connection is current); the view also shows `forbidden`.
- Kubeconfig changes (fsnotify, 300 ms debounce) trigger `Reload`. Unchanged contexts keep their connections and every context keeps its ID; changed and removed ones are dropped and the disconnect hooks run; a source that fails to parse is flagged `invalid` without affecting the others.

### 5.3 The one-plugin-run residual

client-go's exec authenticator refreshes credentials **inside `RoundTrip`** when a request returns 401: it re-runs the plugin once before Spar ever sees the error. So at the moment a token expires, the plugin can run **once** without a click (for an SSO plugin, one browser prompt). Spar cannot prevent that without forking client-go's exec authenticator. Spar does prevent every later run: the informers on that connection are stopped immediately and nothing reconnects until the user does. This is an accepted, documented residual (ledger ruling, Task 28b; ADR 0008).

---

## 6. Initial sync: gzip LIST, not WatchList (BUILT, Task 27)

client-go 1.37 enables `WatchListClient`, and `Bootstrap` sets it too. With it on, every informer did its initial sync over a WatchList stream. **kube-apiserver never gzip-compresses watch responses**, but it does compress LIST responses over 128 KiB. Task 27 measured this against prod-01 (Kubernetes v1.32.4, ~5.7k pods) with `test/live` (read-only):

| Wire format, pods initial sync | Wire bytes | Wall time |
|---|---|---|
| LIST `rv=0`, gzip | **5.97 MB** | **1.08 s** |
| LIST `rv=0`, identity | 47.7 MB | 14.8 s |
| LIST `limit=500`, paged from etcd | 6.0 MB | 12.1 s |
| WatchList, gzip requested | **48.3 MB** | **19.0 s** |
| WatchList, protobuf | 48.2 MB | 40.7 s |

| Cold Subscribe on prod-01 | Before (WatchList) | After (gzip LIST), run 1 | After, run 2 (congested link) |
|---|---|---|---|
| pods (5.7k) | 24.6 s | **4.3 s** | 14.5 s |
| replicasets (4.35k) | 19.1 s | 8.6 s | 12.8 s |
| nodes (81) | 7.1 s | 1.5 s | 5.7 s |

**Decision in code:** `cache.Options.WatchList` defaults to false. The informer's list-watcher reports `IsWatchListSemanticsUnSupported() == true`, so the reflector issues `LIST ?limit=500&resourceVersion=0`, which the watch cache answers in one gzip response, then watches from that RV. WatchList stays available as an opt-in.

- **Instrumentation:** `cache.SyncTiming{Cluster, GVR, Scope, SSAR, FirstList, Synced, Objects, Pages, WatchList}`, last 50 per manager, exposed through `Debug().Timings`. `cluster.ManagerOptions.WrapTransport` is a diagnostics hook used by tests.
- **Regression tests:** `test/envtest/coldsync_test.go` asserts no `sendInitialEvents=true` request, `WatchList == false`, and that every initial LIST response was gzip on the wire; `TestColdSyncWatchListOptIn` checks the opt-in.
- **No envtest regression:** `make perf` (10k pods) cold first snapshot 532–535 ms, warm snapshot 25–31 ms, heap after GC 97–111 MiB (budget 300 MiB). The heap is 13–25 MiB higher than with WatchList, which is the cost of decoding one full LIST.
- **Remaining cost** on the dynamic path: about 1 s of JSON decode for 5.7k pods (protobuf would be ~60 ms but needs typed informers), and the CRD informer sync (0.9–4 s) sits on the critical path of the very first Subscribe. Both are deferred (§12).

---

## 7. Key data-path sequences

### 7.1 Subscribe → snapshot → batched deltas (BUILT)

```mermaid
sequenceDiagram
    autonumber
    participant UI as UI pane, useSubscription
    participant Core as core.Core
    participant CM as cluster.Manager
    participant Hub as stream.Hub
    participant Cache as cache.Manager
    participant K as kube-apiserver

    Note over UI: only when isUsable(cluster) is true
    UI->>Core: Subscribe(Query clusters, gvr, ns, labels, search)
    loop each cluster in Query
        Core->>CM: Get, never Connect
        opt not connected
            Core-->>UI: unreachable, connect it first
        end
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
            Note over Hub: allowed namespaces only,<br/>none gives forbidden
        end
    end
    loop each cluster x scope
        Hub->>Cache: Acquire(cluster, gvr, ns)
        opt informer absent
            Cache->>K: LIST rv=0 gzip, then WATCH, StripTransform
        end
        Cache->>Cache: refs++, cancel grace timer, record SyncTiming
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

- Coalescer merge rules: Add+Update = Add, Add+Remove = nothing, Update+Remove = Remove, Remove+Add = Update.
- After an overflow, the resync snapshot is built from the store *after* the flush, so it is current. The UI treats `resync` as replace.
- Node rows carry `Row.accelerator` (§9). Pod rows carry `containers`, `owner`, `warning` and `notReadySince` (§8.6). Secrets are cached as `PartialObjectMetadata` only.
- `SubscribeObject` uses the same `Acquire`, then emits `object` and later `object` / `object-deleted`.
- An `Acquire` that does not sync returns the informer's last watch error (mapped by `FromK8s`), or `unreachable` on timeout.

### 7.2 Apply with conflict (BUILT backend and UI)

```mermaid
sequenceDiagram
    autonumber
    participant UI as YamlEditor and ConflictDialog
    participant Core as core.Core
    participant K as kube-apiserver
    participant A as audit.FileLogger

    UI->>Core: Apply(ref, yaml, resourceVersion)
    Note over Core: defer record("apply") runs on every exit.<br/>Production scale to 0 asks for native confirmation<br/>before the PUT, then rechecks readOnly and the Conn
    alt cluster tag readOnly, or a Secret on a production cluster
        Core-->>UI: forbidden
    else resourceVersion empty
        Core-->>UI: invalid
    else YAML malformed or apiVersion, kind, name, ns differ from ref
        Core-->>UI: invalid
    else Secret still holds masked values
        Core-->>UI: invalid, reveal first
    else cluster not connected
        Core-->>UI: unreachable, connect it first
    else guards pass
        Core->>K: PUT object with resourceVersion
        alt 409 Conflict
            K-->>Core: Conflict
            Core-->>UI: conflict
            Note over UI: ConflictDialog: yours vs theirs,<br/>reload theirs or re-apply on the new RV
        else 200 OK
            K-->>Core: updated object
            Core-->>UI: Object, managedFields stripped, Secret masked
            Note over UI: no optimistic UI,<br/>table updates from the watch delta
        end
    end
    Core->>A: Entry ts, user, cluster, verb, gvr, ns, name, result, error
```

The guards run first, and the audit entry is written last in a `defer`, so refused attempts are audited too. A failed audit write is logged and never fails the user's action. An `Apply` that takes `spec.replicas` from above zero to zero on a `production` cluster needs a native confirmation; a reconnect while the dialog is open returns `conflict`. `Delete` follows the same pattern, with one extra guard: on a `production` cluster, `DeleteOptions.Confirm` must equal the object name, or the call returns `invalid`. The UI's `ConfirmDeleteDialog` asks for the name (or "delete N" for a bulk delete on production).

### 7.3 Exec session with bash → sh fallback and resize (BUILT backend and terminal UI, Task 21)

```mermaid
sequenceDiagram
    autonumber
    participant UI as Terminal, Task 21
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
        opt bash missing and no output yet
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
- Opening a shell counts as mutating: `readOnly` refuses it (spec §5.7), and tagging a cluster read-only closes its open shells.
- Input sent before the stream starts is buffered (up to 64 KiB) and replayed into the `/bin/sh` fallback. A custom command (**Run command**) skips the fallback. Output is coalesced (16 ms or 64 KiB).
- Log sessions (`OpenLogs`) use the same registry, batch lines every 50 ms or 500 lines, and are audited as `open-logs`.

---

## 8. UI architecture (BUILT unless marked)

```mermaid
flowchart TB
    subgraph shell["app/: AppShell, Workspace"]
        appshell["AppShell<br/>left: ClusterTree, right: Workspace"]
        wsp["Workspace and PaneView<br/>view switch, Back/Forward,<br/>ConnectPlaceholder"]
        keys["usePaneHistoryKeys<br/>cmd-[ and cmd-]"]
    end

    subgraph catalog["features/catalog"]
        tree["ClusterTree<br/>role=tree, roving tab stop"]
        hot["Hotbar<br/>drag, Alt-arrow, opt-cmd-1..9"]
        avatar["ClusterAvatar, providerGlyphs,<br/>color.ts oklch hue"]
    end

    subgraph nav["features/nav"]
        navtree["NavTree<br/>discovery-driven, buildNav"]
        disc["discovery.ts<br/>shared per-transport cache"]
        apps["ApplicationsView<br/>part-of, name, app grouping"]
        follow["usePanesFollowCatalog,<br/>usePaneTypeGuard"]
    end

    subgraph res["features/resources"]
        table["ResourceTable<br/>TanStack Table + Virtual"]
        cells["cells: ContainerDots,<br/>WarningCell, LinkCell"]
        subs["useSubscription"]
        pm["useTableMetrics<br/>30 s, in-flight guarded"]
        filters["Filters<br/>namespaces, labels, search"]
    end

    subgraph det["features/details, editor, actions"]
        dp["DetailPanel<br/>Overview, YAML, Events tabs"]
        reg["overviews/registry<br/>overviewFor(ref)"]
        podov["PodOverview<br/>Task 31"]
        yaml["YamlEditor + ConflictDialog<br/>lazy Monaco chunk"]
        del["ConfirmDeleteDialog,<br/>GuardedButton, useClusterGuards"]
    end

    ov["features/overview<br/>ClusterOverview + GPU inventory"]
    bench["palette, keyboard, settings,<br/>compare, theme, debug, layout"]
    dock["features/dock, logs, terminal"]

    subgraph stores["state/ and features/clusters"]
        cs["clusterStore<br/>clusters, live set, hotbar,<br/>activation, isUsable"]
        panes["panes store<br/>Pane, history, navExpanded"]
        rows["rows.ts<br/>applyEvent, comparators"]
    end

    tp["transport: Wails or Memory"]

    appshell --> tree
    appshell --> wsp
    tree --> hot
    tree --> avatar
    tree --> navtree
    navtree --> disc
    navtree --> panes
    wsp --> table
    wsp --> apps
    wsp --> ov
    wsp --> dp
    table --> cells
    table --> subs
    table --> pm
    table --> filters
    subs --> rows
    dp --> reg
    reg --> podov
    dp --> yaml
    dp --> del
    follow --> panes
    keys --> panes
    tree --> cs
    cs --> tp
    subs --> tp
    pm --> tp
    disc --> tp
    yaml --> tp
    appshell --> bench
    appshell --> dock
    bench --> panes
    bench --> tp
    dock --> tp

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef wip fill:#fef3c7,stroke:#b45309,color:#78350f
    class appshell,wsp,keys,tree,hot,avatar,navtree,disc,apps,follow,table,cells,subs,pm,filters,dp,reg,yaml,del,ov,cs,panes,rows,tp,podov,bench,dock built
```

### 8.1 Catalog tree (Task 28, spec §6.3)

- `ClusterTree` groups contexts under **Local kubeconfigs** by `Info.source` (file or folder; label is the basename, tooltip the full path). The **Cloud accounts** group holds *Connect cloud account…*, which opens `features/cloud/CloudDialog` (provider tabs, scope pickers, results to add); opening it calls nothing. Added clusters are listed under their kubeconfig source.
- Provider detection is backend-side (`cluster.DetectProviderFor`): EKS by `arn:<partition>:eks:` or `*.eks.amazonaws.com`, GKE by `gke_` or `*.gke.goog`, AKS by `*.azmk8s.io`, else generic. Hosts are matched by domain suffix on the parsed hostname. Glyphs are in-house SVG monograms, no vendor logos (ADR 0007).
- `clusterColor(id, override)` derives a stable hue (FNV-1a + murmur finaliser) rendered as `oklch(var(--cluster-l) var(--cluster-c) hue)`; a test checks all 360 hues reach 4.5:1 in both themes. The override is `tags.color`, edited in Settings.
- Connected clusters are listed first in a **Connected** group; the list has search, sort, hide-unreachable and a per-row menu, and **D** or the row button disconnects.
- Each row: chevron (expand = make live and connect), main button (connect, make live, focus), pin, health dot. Production shows a ring, read-only a lock. Long EKS ARNs are middle-truncated.
- Accessible tree: `role=tree` with treeitems at levels 1 (source), 2 (cluster), 3+ (nav), one roving tab stop, ↑/↓/Home/End/←/→/Enter/Space, **P** pins, **R** refreshes discovery.
- **Hotbar:** `role=toolbar`, drag or Alt+←/→ to reorder, ⌥⌘1–9 (Ctrl+Alt off macOS) via `hotbarSlot`; `chordBlocked` ignores editable targets, Monaco, xterm and open dialogs. Order persists through `SetHotbar`; unknown IDs are kept but hidden.

### 8.2 Navigation tree (Task 29, spec §6.4)

- `buildNav(types)` is a pure function over `ListResourceTypes`: Overview, Applications, Nodes, Workloads▸, Config▸, Network▸ (built-ins then Gateway API), Storage▸, Device Resources▸ (`resource.k8s.io`), Namespaces, Events, Access Control▸, GitOps▸ (Drift, Argo CD▸, Flux▸; only where the CRDs are served), Custom Resources▸ (by API group), Cost. An entry appears only if its API is served and folders only if they have children, except Cost, which needs no API group.
- Discovery is loaded only while the cluster is usable, through a shared per-transport cache (`discovery.ts`); an unusable cluster's entry is dropped so a reconnect lists afresh. Retry and Refresh buttons (and **R**) force a reload.
- **Applications:** three subscriptions (deployments, statefulsets, daemonsets, all namespaces) held only while the view is mounted. Groups by `app.kubernetes.io/part-of`, then `app.kubernetes.io/name`, then `app`; unlabelled last; one group per namespace. Health rolls up error > warn (incl. pending) > ok. Grouping is incremental (`createGrouper` keeps unchanged groups by identity; `AppGroupCard` is memoised).
- **Overview** (`ClusterOverview`, BUILT in Task 25) shows cluster totals and the GPU inventory (per vendor, family and product: nodes, GPUs, allocatable, requested, free, NotReady, cordoned) from `ClusterSummary`, polled with `usePolledCall`. MIG rows are labelled in slices.

- **Cost** (`CostView`) reads `CostSummary` when opened, on Refresh and after Settings are saved (`useAppSettings.revision`); prices are edited in Settings ▸ Prices.

### 8.3 Panes and history (Tasks 19, 29, 30)

- `state/panes.ts` (zustand): a `Pane` holds cluster, view (`resources | overview | applications | cost | …`), gvr, filters, sort, hidden and shown columns, selection, compare and link state; `navExpanded` is kept per cluster; `history` per pane.
- `navigate`, `back`, `forward`: in-memory, capped at 50 entries (`HISTORY_LIMIT`); a gvr/view/cluster change clears the forward stack, filter-only changes keep it. ⌘[ / ⌘] and header buttons drive it. `patchPane` clears a selection whose cluster differs from the pane's.
- `usePanesFollowCatalog` moves only the focused, unlocked pane, and only on an explicit `activation`. `usePaneTypeGuard` switches a gvr to the served version, or resets it, once discovery is known.
- Up to 4 panes (`MAX_PANES`), split side by side or stacked, each at least 360 px (Task 26).
- `state/workspace.ts` persists panes, tree state, column widths, pane, detail and dock sizes, dock tabs, theme, text size and cluster list preferences in `localStorage` (Tasks 22, 32). Pane history and live sessions are not persisted.

### 8.4 Live table (Task 19)

- `useSubscription(query)` subscribes only while usable, shows **Syncing…** until the first snapshot (a cold 5.7k-pod sync used to show "0 items" for 25 s), and resets per resource type and cluster.
- `rows.ts` applies `snapshot` / `resync` (replace) and `delta`; comparators are typed by column (`integer`, `number`, `date`) plus numeric extra sort keys (CPU, Memory, ⚠, Containers, GPUs by allocatable).
- `ResourceTable` uses TanStack Table v9 and TanStack Virtual: on prod-01, 5.7k pods rendered with about 32 DOM rows (scroll p50 14 ms, p95 41 ms, Task 19 live check). Column visibility per pane; column widths are resizable and shared per resource type (Task 32).

### 8.5 Detail panel and overview registry (Tasks 20, 31)

- `DetailPanel` has **Overview | YAML | Events** tabs. It holds an object subscription (`useObjectSubscription`) and renders `overviewFor(ref)` from `overviews/registry.ts` (keyed `<group>/<resource>`), falling back to the generic Overview (metadata, labels, annotations, owners, conditions). Kind-specific renderers cover Pods, workloads, Jobs, CronJobs, Services, Ingresses, NetworkPolicies, ConfigMaps, Secrets, PVCs, PVs, Nodes and Namespaces.
- **YAML tab:** `YamlEditor` is a `React.lazy` chunk (main bundle 3.26 MB → 499 kB in Task 20). Secrets load masked; **Reveal** re-fetches with `revealSecret` after a confirm click (disabled on read-only and production clusters). Save calls `Apply` with the loaded RV; a `conflict` opens `ConflictDialog` (yours vs theirs, reload or re-apply).
- **Key editor:** `KeyValueEditor` in the ConfigMap and Secret overviews edits one key through `SetDataKey`; for Secrets it shows values on demand (revealed `Get`), holds them only in component state and drops them on hide, unmount, a change to the object, read-only or production. Leaving an edited value asks first (`leaveGuard`, as in the YAML tab).
- **Delete:** `ConfirmDeleteDialog` with type-the-name on production; `GuardedButton` and `useClusterGuards` disable mutating actions on read-only clusters.
- **BUILT (Task 31):** `PodOverview` registered for `/pods`, with `PropertiesTable`, `VolumesSection` (grouped by type), `ContainerSection` (init and main, status, ports with a disabled **Forward…**, env with `valueFrom` shown as a reference only, mounts, `ProbeChips`, requests and limits incl. accelerators), current usage from `PodMetrics`, and `DetailActions` (Logs, Shell, Edit, Delete, Copy name, Copy kubectl) behind the guards. It also carries Task 20's deferred minors (conflict-on-delete, bulk retry of failures only, re-mask on read-only, last-applied filtering, lazy YAML tab). Built in `18d6700` and `fd77108`, reviewed.

### 8.6 Pod table (Task 30, spec §6.5)

- Columns: ☐, Name, ⚠, Namespace, CPU, Memory, GPUs, Containers, Restarts, Controlled By, Node, QoS, Age, Status. Ready is hidden by default (`pane.shownColumns` can re-enable it).
- `ContainerDots` renders `Row.containers` (backend `resources.PodContainers`: init first, native sidecars flagged). Green = running and ready; amber = not ready, waiting, or not yet reported; red = error, CrashLoopBackOff, image pull errors; grey = completed.
- ⚠: backend `PodWarning` gives CrashLoopBackOff/ImagePull, then Evicted, then OOMKilled. The "not ready for more than 5 min" rule is evaluated **client-side** from `Row.notReadySince` on a shared 1 s clock, so it appears without a new watch event.
- `LinkCell` links (Namespace, Controlled By, Node) resolve the target kind from discovery and navigate the pane with history; unserved kinds render as text.

### 8.7 Metrics polling (Task 30)

- `useTableMetrics(paneId)` calls `PodMetrics` (Pods table) or `NodeMetrics` (Nodes table) every 30 s while the table is mounted, the cluster is usable, and the window is visible; it polls immediately when the window becomes visible again.
- Details poll the same way while shown: `useNodeMetrics` (node Resources card), `useNamespaceMetrics` (pod totals) and `useContainerMetrics` (container sections). The UI fills `ResourceLine.usage`; the backend summaries never query metrics. Bars are usage over allocatable (node) or over the limit, else the request (pod).
- **Charts (Phase 3, M3):** `features/metrics` `MetricsPanel` calls `QueryMetrics` for one chart (pod and node details: CPU, memory, network, filesystem; container sections: CPU, memory) through `usePolledCall`: every poll interval at 1h, otherwise on mount, range change, Refresh and the window becoming visible. The range is kept per detail type (`chartStore`). `TimeSeriesChart` wraps uPlot (`spanGaps: false`, theme variables `--chart-1`…`--chart-6`). The backend renders the only PromQL (`internal/metrics/templates.go`, values quoted), with steps 15 s / 90 s / 6 m / 42 m and rate window `max(4 × step, 2m)`, and fills the step grid with nulls (`core/metrics_query.go`). Node network leaves out virtual interfaces, and node filesystem counts `/dev/` devices only. A node panel reads the root cgroup and, when that has no series in the range (kube-prometheus-stack drops `[id, pod]` `.+;`), the sum of the node's containers (`basis` `containers`, captioned in the panel). Node network has no such sum, since host-network pods would each repeat the node's traffic: it returns no series and a `note` the panel shows instead. Series are matched by the `node` label, else by `instance` being the node name or `<InternalIP>:10250`. Per source and node (`core/metrics_node.go`): one single-flight `count(...{node=N})` probe (a negative kept 5 min), the Node's addresses shared for 30 s, and a containers basis remembered 5 min per panel (network follows the CPU panel's). A waiter on a fetch whose first caller gave up fetches once more. Container charts are the pod's `sum by (container)` CPU and memory filtered in the UI (`PodSeriesProvider`); terminated init containers have none. Samples with gaps on both sides are drawn as points.
- **GPU metrics (M4):** `core/gpu_metrics.go` runs one instant query per DCGM field and joins them by node, `gpu` and `GPU_I_ID`; XID counts are read for one node only (`changes()` over 24 h by GPU UUID, plus one for a non-zero series that appears), and their failure alone leaves them empty; the Nodes table asks only clusters with an NVIDIA node and keeps its last values through a failed read. A series' node is `node`, `kubernetes_node`, `Hostname`/`hostname` or the `instance` host, matched against the Nodes' names and internal addresses, so a value naming no node is never attributed to one; its pod is `exported_pod`, else `pod` unless that names the exporter. GPU charts (`QueryMetrics` panels `gpu-util`, `gpu-fb`, `gpu-temp`, `gpu-power`) select a pod's series by its labels and a node's by the labels that put them on it. UI: `useTableGpus` (Nodes table column), `features/gpu` `GpuTable` and `GpuPanel` (node and pod details), all polled at the metrics interval while shown.
- **In-flight guard:** the next poll is scheduled with a chained `setTimeout` only after the previous call settles, and a sequence ref drops late responses.
- Backend: discovery of `metrics.k8s.io/v1beta1` is cached per `*cluster.Conn` and resource (`pods`, `nodes`) (served: for the connection's life; not served: 5 min). Missing → `not_found` ("metrics-server is not installed"), 503 → `unreachable` (not cached), 403 → a "No permission" notice. CPU is returned in millicores, memory rounded to MiB.

### 8.8 Content Security Policy and local Monaco (Tasks 18, 20)

- The production build injects a CSP `<meta>` (`web/vite.config.ts`, build only): `default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; worker-src 'self'; connect-src 'self'; base-uri 'none'; object-src 'none'; form-action 'none'`. The dev server is exempt (HMR needs inline scripts). The pre-paint theme script is a bundled file (`web/public/theme-init.js`) because inline scripts are refused.
- Dropped files cannot navigate the webview (`DisableWebViewDrop` in `cmd/spar/main.go`, `lib/blockFileDrop.ts`). Links printed in a terminal open only if `http:` or `https:` and after confirmation (`features/terminal/links.ts`, `OpenLinkDialog`).
- Monaco is **bundled locally**: `lib/monaco.ts` calls `loader.config({ monaco })` so `@monaco-editor/react` never loads from a CDN, builds the editor and JSON workers with Vite `?worker`, and pulls in only YAML and JSON. All Monaco use goes through this module.
- **Unverified:** that the CSP does not interfere with Wails IPC was reasoned from Wails' behaviour, not source; the Playwright smoke runs `wails dev`, which has no CSP, so the packaged app still needs a check.

---

## 9. GPU-first data path (spec §4.9, ADR 0006)

```mermaid
flowchart LR
    subgraph node["Node object from the API"]
        lbl["Labels: nvidia.com/gpu.family,<br/>gpu.product, gpu.count, gpu.memory,<br/>amd.com, GKE accelerator labels"]
        ext["Extended resources:<br/>nvidia.com/gpu, mig-*, amd.com/gpu,<br/>gpu.intel.com, habana.ai/gaudi,<br/>google.com/tpu, aws neuron"]
    end

    tbl["AcceleratorResources table<br/>one line per vendor"]
    det["resources.NodeAccelerator<br/>trusted family label, then product table,<br/>then Unknown vendor"]
    acc["Accelerator<br/>vendor, family, product,<br/>memoryMiB, mig, count, allocatable"]
    row["stream Row<br/>row.accelerator on Node rows"]
    cols["Columns: Node Accelerator, GPUs,<br/>Pod GPUs"]
    sort["UI: GPUs column sorts<br/>numerically by allocatable"]
    nr["core.NodeResources<br/>node GET + pods by spec.nodeName"]
    cs["core.ClusterSummary<br/>totals + GPU inventory<br/>by vendor, family, product"]
    podreq["core.PodResources<br/>Pod detail totals, Task 25"]
    icon["UI accelerator icon + family badge<br/>Task 25"]
    card["UI Resources card<br/>Task 25"]
    ov["UI cluster overview, GPU inventory<br/>Task 25"]
    dcgm["DCGM utilisation<br/>Phase 3"]

    ext --> tbl --> det
    lbl --> det
    det --> acc
    acc --> row --> icon
    det --> cols --> row
    row --> sort
    acc --> nr --> card
    acc --> cs --> ov
    acc --> podreq
    dcgm -.-> card
    dcgm -.-> ov

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef wip fill:#fef3c7,stroke:#b45309,color:#78350f
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    classDef ext fill:#dbeafe,stroke:#1d4ed8,color:#1e3a8a
    class lbl,ext ext
    class tbl,det,acc,row,cols,sort,nr,cs built
    class podreq,icon,card,ov built
    class dcgm planned
```

- **Detection order:** the trusted family label (`nvidia.com/gpu.family`, `amd.com/gpu.family`; AMD `AI` maps to CDNA) → the product label mapped through a built-in table with whole-token matching (H100/H200/GH200 → Hopper, B200/GB200 → Blackwell, L40S/L4 → Ada Lovelace, A100 → Ampere, MI300 → CDNA, …) → `Unknown (<vendor>)`.
- **Columns:** Node rows get `Accelerator` (e.g. `H100 80GB · Hopper`) and `GPUs` (`allocatable/capacity`). Pod rows get `GPUs`, the sum of accelerator requests using the scheduler's init/sidecar rule.
- **`NodeResources`:** capacity, allocatable, requested and limits for cpu, memory, ephemeral-storage, pods and each accelerator resource. Requests are summed over non-terminal pods listed (paged) with a `spec.nodeName` field selector, not from a cluster-wide pod informer (ADR 0006).
- **`ClusterSummary`:** totals, plus `GPUInventoryRow{vendor, family, product, nodes, gpus, allocatable, requested, free, notReady, cordoned}`. `free` ignores NotReady and cordoned nodes. For MIG nodes, `gpus` counts physical GPUs and the other fields count slices.
- **UI (BUILT, Task 25):** `AcceleratorIcon` (in-house SVG chip, vendor tint, family badge, MIG mark) with `familyTokens` (contrast-checked colours); `GpuFilterChips` backed by `pane.gpuFilter` (reset on cluster or resource type change) on the Node and Pod tables; `ResourcesCard` in node mode (`NodeResources`) and pod mode (`PodResources`); the `ClusterOverview` GPU inventory (`ClusterSummary`); `summaryCache` for cluster tooltips, dropped on leave, `auth_expired` or disconnect and showing "(as of HH:MM)"; and `usePolledCall` for polled summaries. The Accelerator and GPUs columns sort numerically. Device Resources (DRA) kinds appear in the nav tree (Task 29). Pod totals are computed only in the backend (`PodResources`); the TypeScript copy of the scheduler rule was deleted in the Task 25 fix (`0fc5849`). Open items carried to Tasks 21/22: `usePodResources` reloads on every resourceVersion change, `syncSummaryCache` is installed only in `ClusterTree`, and `cache.Peek` does not check that the entry's conn is current.

---

## 10. Multiple live contexts (spec §4.10, §6.2)

```mermaid
flowchart TB
    subgraph uiw["UI workspace"]
        tree["Catalog tree<br/>live set, explicit activations"]
        p1["Pane<br/>cluster A, any view"]
        p2["Pane 2<br/>cluster B"]
        p3["Compare: merged table<br/>or side-by-side"]
        diff["Object diff<br/>normalizeForDiff + Monaco"]
    end

    subgraph core["core + stream"]
        sub1["Subscribe A"]
        sub2["Subscribe B"]
        subm["Subscribe clusters A,B<br/>header check, else invalid"]
        get["Get A and Get B"]
    end

    subgraph per["Per-cluster state"]
        cA["cluster A: Conn, health, tags"]
        cB["cluster B: Conn, health, tags"]
        iA["informers A, gvr, scope"]
        iB["informers B, gvr, scope"]
    end

    tree --> p1
    tree --> p2
    p1 --> sub1 --> iA --> cA
    p2 --> sub2 --> iB --> cB
    p3 --> subm
    subm --> iA
    subm --> iB
    diff --> get
    get --> cA
    get --> cB

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class tree,p1,p2,p3,diff,sub1,sub2,subm,get,cA,cB,iA,iB built
```

- **Backend (BUILT):** one `cluster.Conn` and health state per cluster. Informers are keyed by `(cluster, GVR, ns)`, so two panes on the same cluster and GVR share one informer. Guards are looked up per `ref.Cluster`, so `readOnly` and `production` apply per pane automatically. A 401 on one cluster drops only that cluster's subscriptions.
- **UI (BUILT):** several clusters can be live at once in the catalog, each with its own health dot, colour and guards; the focused, unlocked pane follows explicit activations.
- **Merged compare (BUILT):** a multi-cluster `Query` fans out to an informer per cluster; `core.Subscribe` compares header signatures (namespaced flag and column names) and returns `invalid` if they differ. Rows carry `cluster`.
- **UI (BUILT, Task 26):** up to 4 panes with linked filters, `useCompare` falling back to side-by-side on `invalid`, and an object diff (`ObjectDiff`, `normalizeForDiff`) that strips `status`, `managedFields`, `resourceVersion`, `uid`, `creationTimestamp`, `generation` and `selfLink`. Secrets are compared masked only. `Pane.locked` exists but no UI sets it.

---

## 11. Data safety and guard flow

```mermaid
flowchart TB
    req["core.API call"] --> kind{"Call type"}
    kind -->|"Subscribe / Get / Events / PodMetrics"| read["Read path"]
    kind -->|"Apply / Delete / OpenExec"| mut["Mutating path"]
    kind -->|"OpenLogs"| logs["Read session, audited as open-logs"]

    read --> conn{"Cluster connected?"}
    conn -->|"no"| nc["unreachable: connect it first<br/>never dials"]
    conn -->|"yes"| sec{"Secret?"}
    sec -->|"cache"| meta["Metadata-only informer<br/>no values cached"]
    sec -->|"Get"| mask{"revealSecret?"}
    mask -->|"no"| masked["data, stringData as ***<br/>last-applied annotation removed"]
    mask -->|"yes"| live["Live GET, values shown,<br/>never cached"]
    conn -->|"yes"| strip["managedFields and<br/>last-applied stripped"]

    mut --> ro{"tag readOnly?"}
    ro -->|"yes"| deny["forbidden"]
    ro -->|"no"| prod{"Delete on production?"}
    prod -->|"confirm != name"| inv["invalid, type the name"]
    prod -->|"ok or not delete"| val["Validate: RV, ref match,<br/>no masked Secret values"]
    val --> conn2{"Cluster connected?"}
    conn2 -->|"no"| nc2["unreachable: connect it first"]
    conn2 -->|"yes"| dynCall["Dynamic client call<br/>or exec session"]
    deny --> aud["audit.jsonl entry"]
    inv --> aud
    nc2 --> aud
    dynCall --> aud

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    class req,kind,read,mut,logs,conn,nc,sec,meta,mask,masked,live,strip,ro,deny,prod,inv,val,conn2,nc2,dynCall,aud built
```

For `Apply`, `Delete` and `OpenExec` the code checks the `readOnly` tag and validates input **before** `core.conn`, so a refusal on a disconnected read-only cluster is still `forbidden` and audited.

| Control | Where enforced | Status |
|---|---|---|
| No cluster contact or plugin run without a user action | `core.conn`, `cluster.autoRetryLocked`, UI `isUsable` | BUILT (ADR 0008; one plugin run per 401 is a residual, §5.3) |
| `readOnly` refuses Apply, Delete, Exec and every C1 action (scale, rollout, CronJob, cordon, drain, bulk delete) and port-forwards (C3) | `core` (not just the UI) | BUILT |
| `production` type-the-name confirmation for Delete, scale to 0, drain, bulk delete (`delete <count>`), Helm rollback and uninstall, and Helm install or upgrade that deletes or scales to zero | `core` + `ConfirmDeleteDialog`, `TypedConfirm` | BUILT |
| `readOnly` refuses Helm install, upgrade, rollback and uninstall; previews are reads | `core` | BUILT |
| `readOnly` refuses Argo CD sync and refresh and Flux reconcile and suspend; a pruning Argo CD sync on production needs the name | `core`, `ArgoSyncDialog` | BUILT |
| Native confirmation for guarded actions | `core/guard.go`, `transport/wails` | BUILT (§11.1) |
| Production ring, read-only lock, disabled actions | `ClusterAvatar`, `GuardedButton`, `useClusterGuards` | BUILT |
| Audit entry for every mutation and exec, including refusals | `core.record` → `audit.FileLogger` | BUILT |
| Secrets cached as metadata only | `cache.newEntry` (metadata informer) | BUILT |
| Secret values never revealed or written on production clusters | `core.Get`, `core.Apply`, `core.SetDataKey`; disabled controls in `KeyValueEditor` and `YamlEditor` | BUILT |
| Secret values masked unless revealed; masked values cannot be applied | `core.render`, `core.Apply`, `YamlEditor` reveal confirm | BUILT (re-mask when a cluster turns read-only: Task 31) |
| `managedFields` and last-applied stripped | `cache.StripTransform`, `core.render` | BUILT |
| `~/.spar` `0700`, files `0600`, atomic config writes | `config` | BUILT |
| No listening ports, bundled assets only, CSP | Wails adapter, `vite.config.ts` | BUILT (CSP vs Wails IPC on the packaged app: unverified) |
| Panic recovery at the UI boundary | `transport/wails` | BUILT |
| AI providers off until set up, keys in the Keychain, `aiPolicy` setting; loosening it, a new non-loopback endpoint (or one newly marked local) and `preview: never` need the native confirmation | `ai`, `core` | BUILT (A1) |
| AI redaction and `aiPolicy` enforcement before context is read and before it is sent | `ai`, `core` | BUILT (A2, A3) |
| AI read-only tools | `ai`, `core` | BUILT (A4) |
| Impersonation + SubjectAccessReview per user | server mode | PLANNED (Phase 5) |

**AI redaction and context builder (BUILT, Phase 4, A2; ADR 0011).** `internal/ai`: `SanitizeObject` (structure: Secret values, credential-named fields, `managedFields`, last-applied), `Redact` (patterns plus the user's own) and `BuildContext`, which returns `<cluster-data>` blocks in priority order within a token budget, keeping at most the newest 1 MiB of a container's log (32 MiB read) and stopping when its context is done.

**Diagnose (BUILT, Phase 4, A3).** `core.PreviewAI` and `core.StartAI` check the cluster's `aiPolicy`, then read evidence through the existing object, event and log paths (`ai_evidence.go`; optional reads refused by RBAC are left out). A preview is kept under a `previewId` (16 at most, 10 minutes) and sent unchanged, once, by the `StartAI` that names it; anything else is `conflict`. Without one, the evidence is gathered inside the session, so stopping it sends nothing. The reply streams as `session-data` events of an `ai` session (`ai` field: text, usage, answer, error), is cancelled with the session, and is audited per model request (`verb: ai`). Threads are held in memory only.

**Ask (BUILT, Phase 4, A4).** `ai.ReadOnlyTools` is the fixed list of five reads over an `ai.Reader`, which `core` implements (`ai_tools.go`): every read checks the cluster's `aiPolicy`, the question's scope and that the cluster is connected, uses a running informer or a live read, and returns sanitised, redacted text. `ai.RunLoop` runs at most 12 calls in 6 turns, then one request without tools, and wraps every result in a `<cluster-data>` block of at most 32 KiB, less when the context window is nearly full. `core` wraps the provider so that every model request rechecks the policy of each cluster the conversation holds data of, and is audited.

**Explain and suggested fixes (BUILT, Phase 4, A5).** An `explain` request names a field path (`""` is the document). `core` reads the object and the cluster's OpenAPI v3 document (the one YAML validation caches, CRDs included), and `ai.ExplainBlocks` sends the field's schema, then the sanitised object. Only Diagnose answers carry a patch. It is marked `patchApplies` only when it is one document naming exactly the thread's object, not a Secret, free of redaction and truncation marks, and the model was shown the whole object without characters redaction alters. Such a patch is re-encoded as `Apply` parses it, keeps the object's `status` and last-applied annotation, and is applied with the `resourceVersion` of the object the evidence was read from.

### 11.1 Phase 0 security model (as built)

The webview is treated as untrusted for actions that widen access or remove protection.

- **Guard tags follow the context.** `config.yaml` stores each entry's kubeconfig file and context name next to `production`/`readOnly` (`internal/config/config.go`). `cluster.Manager` applies tags only where that binding matches, re-keys them when cluster IDs shift, and moves them on `RenameContext`; a caller of `UpdateConfig` cannot move them to another context (`internal/cluster/manager.go`, `kubeconfig_edit.go`). An entry without a binding is bound to the context holding its ID on load.
- **Stale connections are torn down.** Reload, reconnect and auth expiry run the disconnect hooks, which close the cluster's sessions, subscriptions, informers and CRD watches (`internal/cluster/manager.go`, `internal/core/core.go`); `cache.Acquire` also rebuilds an entry built on a replaced connection (`internal/cache/manager.go`).
- **Native confirmation, outside the webview** (`internal/core/guard.go`, `core.go`, `settings.go`, `objects.go`). `core.Options.Confirm` / `Deps.Confirm` is the Wails question dialog, default Cancel; with no dialog the action is denied (`internal/transport/wails/app.go`). It covers: clearing `readOnly` or `production` (`SetClusterTags`, `SaveSettings`), adding kubeconfig sources (`SaveSettings`), saving a kubeconfig that adds or changes an exec or auth-provider user (`WriteKubeconfig`), and scaling to zero on a production cluster (`Apply`). Edits made to a kubeconfig outside Spar are reloaded without a prompt.
- **Kubeconfig access is narrow** (`internal/cluster/kubeconfig_edit.go`). Only files listed by the configured sources that parse as a kubeconfig with contexts (or did earlier in this run, so they can be repaired) can be read or written; symlinks must resolve to a regular file that is a configured file source or lies in a folder source. Writes are validated, serialised, atomic at `0600`, and preceded by a `<file>.bak.<UTC time>` backup (newest 5 kept).
- **Audit** (`internal/audit/audit.go`, `internal/core`). Verbs: `connect`, `disconnect`, `set-tags`, `save-settings`, `kubeconfig-write`, `reveal-secret`, `apply`, `delete`, `open-logs`, `exec` (with container and command), refusals included. Entries carry the app version, and error text is reduced to the code and a safe message. The file is `0600`, rotated at 10 MiB, 5 rotated files kept. A failed write is logged, not fatal.
- **Resource limits.** 64 sessions (`internal/ops/session.go`), 256 subscriptions (`internal/stream/hub.go`), log lines 64 KiB and batches 500 lines or 1 MiB (`internal/ops/logs.go`), exec output chunks 64 KiB and early input 64 KiB (`internal/ops/exec.go`, `session.go`), 30 s timeout on bound calls (`internal/transport/wails/app.go`; dialog-bound `SaveTextFile` excepted).
- **Local files.** `~/.spar` is tightened to `0700` on start; a `config.yaml` that does not parse is copied aside and replaced by defaults with a visible warning (`internal/config/config.go`, `internal/core/bootstrap.go`).
- **Webview.** Build-time CSP, blocked file drops and confirmed `http(s)`-only terminal links (§8.8).

---

## 12. Known gaps and deferred items

Open "minor (deferred)" items from the controller ledger and post-merge reviews, plus spec drift. Items known to be closed are left out; not every carried item was re-verified against the current code.

### 12.1 Spec drift

| Item | Detail |
|---|---|
| Discovery disk cache | Closed: preferred resources cached in `~/.spar/cache/discovery/<cluster>/<crd-set>.json` (hashed names), keyed by the CRD set, 6 h TTL. |
| `MarkDegraded` unused | Closed: an informer 403 marks the cluster degraded. |
| Exec shell order | Closed: bash then sh kept; spec updated; Run command adds the custom command. |
| Pane persistence | Closed: panes persist (Task 22) and restored panes show Connect. |

### 12.2 Backend

| Area | Deferred item | From |
|---|---|---|
| cluster | Retry timer select can fire after stop or after Reload re-adds the context. | T4 |
| cluster | Dial uses the caller's context; a caller cancel reads as unreachable. | T4 |
| cluster | No catch-up Reload after watches are registered; symlink targets edited in place are not seen; folder expansion skips symlinked kubeconfigs. | T3, T5 |
| cluster | A missing context reads as `unreachable`, not `invalid`. | T16 |
| cache | A stale `lastErr` can report `forbidden` on timeout after an RBAC grant; `Acquire` can return a handle on an informer stopped by Shutdown. | T8 |
| cache | Unpaged LIST peak memory at very large scale (~585 MB body + 2–3 GB transient at 50k pods). Planned fix: WatchList above an object threshold or per-cluster config. | T27 ruling |
| cache | CRD informer sync (0.9–4 s) is on the critical path of the first Subscribe; JSON decode ~1 s per 5.7k pods; `SyncTiming.Pages` counts failed LISTs. | T27 |
| core | CRD watch retry without RBAC stalls `ListResourceTypes` under `loadMu` every 30 s. | T16 |
| core | `Delete` has no UID precondition; `CloseAll` timeout branch should cancel first. | T16 |
| core | `cache.Manager` calls `cluster.Get` under its mutex while `SetTags` holds the cluster mutex during file I/O (latency coupling, not deadlock). | T16 |
| core | Bulk delete on production sends each name as its own confirm token; only the UI's "delete N" guards bulk deletes (backend bulk-confirm field: Phase 2). | T20 |
| core | A failed audit write warns instead of blocking the mutation (open decision). | Phase 0 |
| core | A transient non-503 metrics discovery error is cached as "not served" for 5 min. | T30 |
| ops | A keystroke can be lost in the bash-to-sh switch; exit codes 126/127 with no output may hide a missing shell. | T15, T23 |
| resources | `NodeAccelerator` computed 3× per row; GPU sidecar rule duplicated; float printer values render as `1e+06`; `Init:ExitCode:` classified as pending. | T7, T24 |
| tests | Flaky tests and two waits without a timeout are being fixed in Phase A. | T28b, T23 |

### 12.3 UI

| Area | Deferred item | From |
|---|---|---|
| desktop | CSP vs Wails IPC confirmed by reasoning only; verify on the packaged app. Makefile `wails` path ignores `GOBIN`; dev-only HMR listener leak. | T18 |
| dock | Tab roles and arrow keys; log scroller and terminal lack accessible names; input and resize errors are swallowed. | T21 |
| settings | Kubeconfig reads are not audited; rename and namespace edits rewrite the file without comments; changing a connected context's namespace disconnects it. | T33 |
| table | Rows sorted twice per batch; evicting the oldest buffered delta above 10k events leaves a silent gap. | T19 |
| editor | A stale informer event with an older RV can raise a false "Changed on server". | T20 |
| catalog | Alt+→ also expands a tree node. | T28 |
| nav | Non-CRD types outside the fixed list (aggregated APIs, admission policies, flowcontrol) are not listed; an "Other APIs" folder is planned. The live prod-01 nav check is still pending. | T29 |
| pods | ⚠ sort order refreshes only on re-sort. Back across clusters can lose that entry's namespaces and sort (reported in Task 30; unverified whether since fixed). | T30 |

---

## 13. Server-mode deployment (Phase 5, PLANNED)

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

- Kubernetes RBAC stays the only authorisation source (ADR 0005). Cached reads run as Spar's service account, filtered per user by `SubjectAccessReview`.
- Clusters are admin-defined, with credentials from a Secret, in-cluster config or Vault (e.g. `cluster/ss-inw03-nvcf-cluster`). Users never upload kubeconfigs.
- Hardened defaults: node shell off, port-forward paths bound to the session, AI keys server-only and rate-limited per user, strict CSP, audit to stdout.
- **Reuse:** `cache.Scopes` already performs SelfSubjectAccessReview for the desktop identity; Phase 5 adds a per-user `SubjectAccessReview` in front of the hub. The WS transport plugs in behind the existing UI `Transport` interface.

---

## 14. Testing and tooling (BUILT)

| Layer | Where | Run with |
|---|---|---|
| Go unit | `internal/*/…_test.go` | `make test` (`go test ./internal/...`; the task reports also run `-race`) |
| Lint and spelling | golangci-lint (Go), oxlint (web), codespell | `make lint`, `npm --prefix web run lint`, `make spell` |
| envtest integration (real kube-apiserver 1.37 + etcd, setup-envtest pinned v0.25.2) | `test/envtest`: lifecycle, RBAC scopes, conflict, auth expiry (401 simulated at the transport), cold-sync gzip LIST | `make test-envtest` |
| Performance (10k pods) | `test/envtest/perf_test.go` (tags `envtest perf`) | `make perf` |
| Live, read-only measurements | `test/live/coldsync_test.go` (tag `live`) | `SPAR_LIVE_CONTEXT=<ctx> go test -tags live -count=1 -v -run ColdSync ./test/live/` |
| Frontend unit | Vitest + Testing Library under `web/src` | `npm --prefix web test` |
| kind e2e | `test/e2e` | `make test-e2e` |
| Playwright smoke (real app under `wails dev`, kind only) | `web/e2e` | see README |
| CI and release | `.github/workflows` | GitHub Actions; macOS builds only |

---

## 15. Phase map

```mermaid
flowchart LR
    subgraph P1["Phase 1: Core desktop"]
        b1["Backend: Tasks 1-16, 24<br/>perf 27, catalog 28, auth expiry 28b"]
        t17["envtest + perf<br/>Task 17"]
        u1["UI: 18 shell, 19 table,<br/>20 detail, 29 nav, 30 pods,<br/>31 Pod detail, 25 GPU UI"]
        u2["21 logs and terminal,<br/>32 resizing, 22 palette,<br/>33 settings, 26 panes"]
        u3["23 kind e2e, Playwright, CI"]
    end
    P0["Phase 0: security hardening,<br/>signed release pipeline"]
    P2["Phase 2: Ops<br/>multi-pod logs, port-forward,<br/>actions, drain, node shell, helm,<br/>cloud discovery, GitOps, Security"]
    P3["Phase 3: Metrics<br/>Prometheus/Mimir, DCGM,<br/>charts, Cost view"]
    P4["Phase 4: AI<br/>providers, context builder,<br/>redaction, Diagnose, Explain, Ask"]
    P5["Phase 5: Server mode<br/>WS transport, OIDC, impersonation,<br/>SAR, Vault registry, Helm chart"]
    P6["Phase 6: Polish<br/>saved views, extension API,<br/>auto-update"]

    b1 --> t17 --> u1 --> u2 --> u3 --> P0 --> P2 --> P3 --> P4 --> P5 --> P6

    classDef built fill:#dcfce7,stroke:#15803d,color:#14532d
    classDef planned fill:#f3f4f6,stroke:#6b7280,stroke-dasharray:5 4,color:#374151
    class b1,t17,u1,u2,u3,P0 built
    class P2,P3,P4,P5,P6 planned
```

All Phase 1 tasks are merged. Still open before v1: the final whole-codebase review and the spec §11.1 acceptance walkthrough.

| Component | Package / path | Phase (task) | Status |
|---|---|---|---|
| Error model | `internal/apierr` | 1 (T1) | BUILT |
| Config, cluster tags, hotbar, colour | `internal/config` | 1 (T2, T28) | BUILT |
| Kubeconfig, connections, health, watch | `internal/cluster` | 1 (T3–5) | BUILT |
| Discovery, columns, status | `internal/resources` | 1 (T6–7) | BUILT |
| Informer cache, SSAR scope | `internal/cache` | 1 (T8–9) | BUILT |
| Query, coalescer, hub | `internal/stream` | 1 (T10–11) | BUILT |
| Audit log | `internal/audit` | 1 (T12) | BUILT |
| Sessions, logs, exec | `internal/ops` | 1 (T13–15) | BUILT |
| `core.API` facade, guards | `internal/core` | 1 (T16) | BUILT |
| envtest suite, 10k-pod benchmark | `test/envtest` | 1 (T17) | BUILT |
| Accelerator model, GPU columns, summaries | `internal/resources`, `internal/core` | 1 (T24) | BUILT |
| Cold-sync perf: gzip LIST, SyncTiming, live tests | `internal/cache`, `test/live` | 1 (T27) | BUILT |
| Provider detection, hotbar API, no implicit connects, gated retry | `internal/cluster`, `internal/core` | 1 (T28) | BUILT |
| 401 → auth_expired, stop informers, stale-conn guard | `internal/cache`, `cluster`, `stream`, `core` | 1 (T28b) | BUILT |
| Pod rows, warnings, `PodMetrics` | `internal/resources`, `internal/core` | 1 (T30) | BUILT |
| Discovery disk cache `~/.spar/cache/discovery` | `internal/core` | 1 (spec §4.6) | BUILT |
| Wails adapter, `cmd/spar`, transport, CSP, cluster store | `internal/transport/wails`, `cmd/spar`, `web/` | 1 (T18) | BUILT |
| Live table, filters, pane model | `web/` | 1 (T19) | BUILT |
| Detail panel, YAML edit, conflict view, guarded delete, secret reveal | `web/` | 1 (T20) | BUILT |
| Catalog tree, provider glyphs, colours, hotbar | `web/src/features/catalog` | 1 (T28) | BUILT |
| Navigation tree, Applications, Device Resources | `web/src/features/nav` | 1 (T29) | BUILT |
| Pod table, container circles, QoS, links, metrics, history | `web/src/features/resources`, `state/` | 1 (T30) | BUILT |
| Rich Pod detail, overview registry, detail actions | `web/src/features/details/overviews` | 1 (T31) | BUILT |
| GPU-first UI (`AcceleratorIcon`, `familyTokens`, `GpuFilterChips`, `ResourcesCard`, `ClusterOverview` GPU inventory, `summaryCache`, `usePolledCall`) | `web/src/features/gpu`, `overview`, `details`, `resources` | 1 (T25) | BUILT |
| Logs / terminal dock (`Dock`, `dockStore`, `LogsPane`, `RingBuffer`, `TerminalPane`) | `web/src/features/dock`, `logs`, `terminal` | 1 (T21) | BUILT |
| Resizable columns, detail panel, dock | `web/src/features/layout` | 1 (T32) | BUILT |
| Palette, keyboard, persistence, theme, debug panel | `web/src/features/palette`, `keyboard`, `theme`, `debug`, `state/` | 1 (T22) | BUILT |
| Settings and in-app kubeconfig editing | `web/src/features/settings`, `internal/core`, `cluster` | 1 (T33) | BUILT |
| Split panes, compare, cross-cluster diff | `web/src/features/compare`, `state/`, `app/` | 1 (T26) | BUILT |
| kind e2e, Playwright, CI | `test/e2e`, `web/e2e`, `.github/workflows` | 1 (T23) | BUILT |
| Security hardening, signed releases | `internal/*`, `web/`, `.github/workflows/ci.yml` (release stage) | Phase 0 | BUILT |
| Workload and node actions, drain with preview, backend bulk delete | `internal/core/actions.go`, `rollout.go`, `drain.go`; `web/src/features/actions` | 2 (C1) | BUILT |
| Port-forward with reconnect and saved forwards | `internal/forward`, `internal/core/forward.go`; `web/src/features/forwards` | 2 (C3) | BUILT |
| Helm: releases, history and diff, rollback, uninstall, install and upgrade with rendered preview, repositories and charts (Helm v4, ADR 0009) | `internal/helm`, `internal/core/helm.go`; `web/src/features/helm`, `features/dock/HelmPane.tsx` | 2 (C4) | BUILT |
| GitOps: Argo CD and Flux tables, resource tree, actions, drift list | `internal/core/gitops.go`, `internal/resources/gitops.go`; `web/src/features/gitops` | 2 (C5) | BUILT |
| Security Center: posture checks, suggested fixes, Trivy Operator reports | `internal/security`, `internal/core/security.go`; `web/src/features/security` | 2 (C6) | BUILT |
| Schema validation in the YAML editor, Warning events | `internal/schema`, `internal/core/validate.go`, `internal/core/warnings.go` | 2 (C8) | BUILT |
| Cloud discovery: EKS, GKE and AKS through the user's CLIs, managed kubeconfigs | `internal/cloud`, `internal/core/cloud.go`; `web/src/features/cloud` | 2 (C7) | BUILT |
| Prometheus/Mimir sources, charts, Cost | `internal/metrics`, `internal/core`; `web/src/features/metrics`, `features/cost` | 3 (M1-M3, M5) | BUILT |
| DCGM GPU metrics | `internal/metrics`, `internal/core` | 3 (M4) | PLANNED |
| AI providers | `internal/ai`, `internal/core`; Settings → AI | 4 (A1) | BUILT |
| AI context builder, redaction, Diagnose | `internal/ai`, `internal/core` | 4 (A2, A3) | BUILT |
| AI Ask | `internal/ai`, `internal/core` | 4 (A4) | BUILT |
| AI Explain and suggested fixes | `internal/ai`, `internal/core`, `internal/schema` | 4 (A5) | BUILT |
| WS transport, OIDC, impersonation, Vault | `internal/transport/ws`, `cmd/spar-server` | 5 | PLANNED |
| Extension API, saved views, auto-update | n/a | 6 | PLANNED |
