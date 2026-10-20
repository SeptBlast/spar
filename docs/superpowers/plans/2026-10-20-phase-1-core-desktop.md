# Spar Phase 1 — Core Desktop Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A working Spar desktop app that connects to every kubeconfig context and does the following. It browses any resource type or CRD in live, virtualised tables. It shows details, YAML and events. It edits YAML with conflict detection, and deletes with production guards. It streams logs and opens a shell. Every mutation is audited.

**Architecture:**
- A Go core (`internal/core`) is the only API. It sits over dynamic informers that are reference-counted and stop after a grace period (`internal/cache`).
- A subscription hub (`internal/stream`) sends precomputed rows to the UI as 150ms delta batches.
- The Wails v2 desktop adapter binds the core and pushes every event on one channel, `spar:event`.
- A React 19 UI consumes it through a `Transport` interface. The interface exists so the Phase 5 WebSocket transport can be added later.

**Tech Stack:**
- Backend: Go 1.27; `k8s.io/client-go` / `api` / `apimachinery` v0.37.x; `k8s.io/kubectl` v0.37.x (describe helpers not used; drain is Phase 2); `sigs.k8s.io/controller-runtime/pkg/envtest` (tests only); `github.com/fsnotify/fsnotify`; `github.com/wailsapp/wails/v2` v2.17.0; `sigs.k8s.io/yaml`.
- Frontend: React 19, TypeScript, Vite, Tailwind v4, shadcn/ui, `@tanstack/react-table`, `@tanstack/react-virtual`, `monaco-editor` + `@monaco-editor/react` (bundled locally), `@xterm/xterm` + `@xterm/addon-fit`, `cmdk`, `zustand`, Vitest + Testing Library, Playwright.

**Spec:** `docs/superpowers/specs/2026-10-19-spar-design.md` (§3, §4, §5.1, §5.2, §5.5 Phase 1 part, §5.7, §6, §9, §10, §11.1)

---

## Decisions this plan makes (spec open points)

| Item | Decision |
|---|---|
| Q1 Wails v2 vs v3 | **Wails v2.17.0.** v3 is still `3.0.0-beta.x` (beta.33 on 2026-10-19) |
| Helm major (Phase 2) | Helm **v4.3.x** is now current. The Phase 2 plan must target the v4 SDK, not the v3 the spec names. Not used in Phase 1 |
| Package manager | `npm` (Node 26 is installed; no pnpm/corepack) |
| Cluster ID | Kubeconfig context name. If the name repeats across files, later ones become `<context>@<file basename>` |
| Push event types | Spec §3.4 list **plus** `object` and `object-deleted` (single-object subscriptions for the detail panel) |
| Health probe | `GET /version` with a **5s** timeout |
| Kubeconfig reload debounce | **300ms** |
| Error transport | Wails rejects with `error.Error()`. Core errors serialise to JSON `{"code":"…","message":"…"}`, which the UI decodes |
| Added 2026-10-20 (user request) | **GPU-first** (spec §4.9, §6.1) and **multiple live contexts** (spec §4.10, §6.2) are Phase 1 scope. They are delivered as Tasks 24–26. |
| Execution order | 1–16 → **24** → 17 → 18 → 19 → 20 → **25** → 21 → 22 → **26** → 23. Task 19 builds the workspace as panes from the start, so Task 26 adds splitting without a rewrite. |
| Added 2026-10-20 (second user request) | Cluster catalog and hotbar (§6.3), per-cluster navigation tree incl. Device Resources/DRA (§6.4), Pod table with container circles, QoS, links and metrics-server usage (§6.5), rich Pod detail (§6.6), resizable layout, themes and in-app settings/kubeconfig editing (§6.7), plus a cold-sync perf fix. Delivered as Tasks 27–33. GitOps (Argo CD/Flux, §6.8), Security Center (§6.9) and cloud account discovery go to Phase 2. |
| Execution order (revised) | … 19 → 20 → **27** → **28** → **29** → **30** → **31** → 25 → 21 → **32** → 22 → **33** → 26 → 23 |

## Global Constraints

- Module path `github.com/SeptBlast/spar`; Go 1.27; Wails v2.17.0; client-go v0.37.x (all `k8s.io/*` at the same minor).
- Desktop mode opens **no TCP listener**. The webview loads only bundled assets: Monaco and fonts are bundled, nothing comes from a CDN.
- `~/.spar/` is `0700`; files inside it are `0600`.
- Informer idle grace period is **60s**. Stream batch window is **150ms**. Per-subscription queue limit is **2,000**; on overflow, send `resync`.
- Log batching is **50ms or 500 lines**, whichever comes first. The UI log ring buffer defaults to **100,000 lines**.
- Reconnect backoff is **1s → 60s**, exponential.
- The informer transform strips `metadata.managedFields` and the `kubectl.kubernetes.io/last-applied-configuration` annotation.
- Secrets are watched **metadata-only**. Values are returned only when `GetOptions.RevealSecret` is true, and are never cached.
- No optimistic UI. Views change only from watch events.
- Error codes are exactly `unreachable`, `forbidden`, `conflict`, `not_found`, `invalid`, `auth_expired`, `internal`.
- `readOnly` is enforced in `internal/core`, not only in the UI. Deleting on a `production` cluster requires `DeleteOptions.Confirm == name`, also enforced in core.
- Every mutation (apply, delete) and every session open (exec) writes an audit entry to `~/.spar/audit.jsonl`.
- Commit messages: Conventional Commits. **No Claude/AI attribution trailers** (user instruction).

## Review Focus

Five ways this is most likely to break on real use:
1. **Exec-auth kubeconfig whose plugin fails or hangs** (`aws eks get-token` with expired SSO, NetBird route down). The cluster must become `auth_expired` or `unreachable` within the 5s probe timeout. It must never hang the UI or block other clusters. **Test:** Task 4, `TestHealthExecPluginFailureIsAuthExpired` and `TestProbeTimeoutIsUnreachable`.
2. **Kubeconfig edited while the app runs** (`aws eks update-kubeconfig` adds a context, or a half-written file is saved). A new context appears without a restart. A malformed file marks only that source invalid, and contexts from other sources stay. **Test:** Task 5, `TestWatcherPicksUpNewContext` and `TestWatcherMalformedFileKeepsOtherSources`.
3. **Namespace-only RBAC and "All namespaces"** (common on EKS UAT access entries). A cluster-wide list is denied, so the subscription returns `forbidden` with a message telling the user to pick a namespace. The namespace picker falls back to the context's default namespace. **Test:** Task 9, `TestScopeAllNamespacesDeniedIsForbidden`; Task 17, `TestEnvtestNamespaceScopedUser`.
4. **Object deleted while open in the detail panel or editor.** The panel shows a "deleted" state from an `object-deleted` event. Save returns `not_found` and doesn't crash. **Test:** Task 11, `TestObjectSubscriptionEmitsDeleted`; Task 20, `DetailPanel shows deleted banner`.
5. **Odd pod and CRD shapes.**
   - Logs for a container that hasn't started, or `previous` with no previous instance, show the API error in the pane as `invalid`.
   - A CRD printer column with a bad JSONPath or a missing field renders an empty cell; it never fails the row.
   - **Test:** Task 7, `TestCRDColumnBadJSONPathIsEmpty`; Task 14, `TestLogsAPIErrorSurfacesAsInvalid`.

---

## File Structure

```
go.mod / go.sum
Makefile                                  build, test, lint, envtest, e2e, perf, dev targets
.golangci.yml
.github/workflows/ci.yml
internal/apierr/apierr.go                 Error{Code,Message}, codes, FromK8s, JSON marshalling
internal/event/event.go                   Event union type + Emitter func type (shared by stream/cluster/ops/core)
internal/config/config.go                 ~/.spar config load/save, ClusterTags
internal/cluster/kubeconfig.go            source discovery, context loading, ID dedupe
internal/cluster/manager.go               connections, Info, Connect, state machine, backoff
internal/cluster/health.go                probe + error classification
internal/cluster/watch.go                 fsnotify watcher with debounce → reload
internal/resources/registry.go            discovery → []ResourceType, categories
internal/resources/columns.go             ColumnDef, builtin kind columns, CRD printer columns
internal/resources/status.go              row status classification (ok|warn|error|pending)
internal/cache/manager.go                 informer acquire/release/grace, ActiveCount
internal/cache/transform.go               strip transform
internal/cache/scope.go                   SelfSubjectAccessReview scope selection
internal/stream/query.go                  Query, Row, matcher
internal/stream/coalesce.go               per-subscription pending change set
internal/stream/hub.go                    subscriptions, snapshot/delta/resync, object subscriptions
internal/audit/audit.go                   Entry, FileLogger
internal/ops/session.go                   session registry
internal/ops/logs.go                      log streaming + batching
internal/ops/exec.go                      exec with WS→SPDY fallback, resize queue
internal/core/api.go                      API interface + request/response types
internal/core/core.go                     implementation wiring all of the above
internal/transport/wails/app.go           Wails-bound struct, error JSON, event emit
cmd/spar/main.go                          Wails entry
cmd/spar/wails.json                       frontend:dir ../../web
web/embed.go                              package web: //go:embed all:dist; Dist() fs.FS
web/…                                     React app (see Tasks 18–22)
test/envtest/…                            envtest integration + perf (build tag perf)
test/e2e/…                                kind e2e (build tag e2e)
```

---

### Task 1: Repository scaffold and error model

**Files:**
- Create: `go.mod`, `Makefile`, `.golangci.yml`, `internal/apierr/apierr.go`, `internal/event/event.go`
- Test: `internal/apierr/apierr_test.go`

**Interfaces:**
- Produces:
  - `apierr.Code` (string type) and constants `Unreachable="unreachable"`, `Forbidden="forbidden"`, `Conflict="conflict"`, `NotFound="not_found"`, `Invalid="invalid"`, `AuthExpired="auth_expired"`, `Internal="internal"`.
  - `type Error struct{ Code Code \`json:"code"\`; Message string \`json:"message"\` }`. Its `Error()` returns the JSON encoding.
  - `apierr.New(code Code, format string, args ...any) *Error`
  - `apierr.FromK8s(err error) *Error`
  - `apierr.As(err error) *Error`, which wraps non-`*Error` values as `Internal`.
  - `event.Event`: a struct with `Type string` plus omitempty payload fields filled in by later tasks: `SubID`, `Columns`, `Rows`, `Added`, `Updated`, `Removed`, `Object`, `Cluster`, `SessionID`, `Data`, `Lines`, `Error *apierr.Error`.
  - `type event.Emitter func(event.Event)`.
- Makefile targets: `test` (`go test ./internal/...`), `lint`, `envtest-assets`, `test-envtest`, `test-e2e`, `perf`, `web` (`npm --prefix web ci && npm --prefix web run build`), `dev` (`cd cmd/spar && wails dev`), `build` (`cd cmd/spar && wails build`).

- [ ] **Step 1: `go mod init github.com/SeptBlast/spar`; set `go 1.27`.**
- [ ] **Step 2: Write failing tests** in `apierr_test.go`:
  - `TestFromK8sMapsStatus`, table-driven over `apierrors.NewForbidden`→`forbidden`, `NewNotFound`→`not_found`, `NewConflict`→`conflict`, `NewUnauthorized`→`auth_expired`, `NewInvalid`→`invalid`, `NewBadRequest`→`invalid`, `*net.OpError`→`unreachable`, `context.DeadlineExceeded`→`unreachable`, `errors.New("x")`→`internal`.
  - `TestErrorIsJSON`: `New(Conflict,"rv %s","1").Error()` == `{"code":"conflict","message":"rv 1"}`.
  - `TestFromK8sPassesThroughApierr`: an `*Error` comes back unchanged.
- [ ] **Step 3: Run** `go test ./internal/apierr/` → FAIL (undefined).
- [ ] **Step 4: Implement** `apierr.go` and `event.go`. `FromK8s` uses the `apierrors.Is*` helpers, then `errors.As` for `*net.OpError`, `*url.Error` and `context.DeadlineExceeded`.
- [ ] **Step 5: Run** `go test ./internal/apierr/` → PASS. Run `make lint` → no findings.
- [ ] **Step 6: Commit** `chore: scaffold module, Makefile, lint config and error model`

---

### Task 2: Config (`~/.spar/config.yaml`)

**Files:**
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Produces:
  - `type ClusterTags struct{ Production bool \`json:"production"\`; ReadOnly bool \`json:"readOnly"\` }`
  - `type Config struct{ Kubeconfigs []string \`json:"kubeconfigs"\`; Clusters map[string]ClusterTags \`json:"clusters"\` }`, serialised as YAML through `sigs.k8s.io/yaml`.
  - `config.Dir() (string, error)`: `$SPAR_HOME` if set, else `~/.spar`. Creates the directory with `0700`.
  - `config.Load(dir string) (*Config, error)`: a missing file gives an empty Config with no error.
  - `(*Config).Save(dir string) error`: writes atomically (temp file + rename) with mode `0600`.
  - `(*Config).Tags(clusterID string) ClusterTags`
  - `(*Config).SetTags(clusterID string, t ClusterTags)`

- [ ] **Step 1: Write failing tests:**
  - `TestLoadMissingIsEmpty`
  - `TestSaveLoadRoundTrip`: tags for `prod-01` survive the round trip.
  - `TestSavePermissions`: file mode `0600`, dir mode `0700`, using `t.TempDir()` as `SPAR_HOME`.
  - `TestLoadMalformedReturnsInvalid`: error code is `invalid`.
- [ ] **Step 2: Run** `go test ./internal/config/` → FAIL.
- [ ] **Step 3: Implement** `config.go`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(config): load and save ~/.spar config with cluster tags`

---

### Task 3: Kubeconfig sources and context loading

**Files:**
- Create: `internal/cluster/kubeconfig.go`
- Test: `internal/cluster/kubeconfig_test.go`, plus fixtures under `internal/cluster/testdata/` (`a.yaml` with contexts `dev` and `prod`; `b.yaml` with context `dev`; `bad.yaml` malformed; dir `folder/` holding `c.yaml` and `.hidden.yaml`).

**Interfaces:**
- Produces:
  - `type Context struct{ ID, Name, File, ClusterName, User, Namespace, Server string }`
  - `type SourceError struct{ Path string; Err *apierr.Error }`
  - `cluster.DefaultSources() []string`: the `$KUBECONFIG` entries split by `os.PathListSeparator`, else `~/.kube/config`.
  - `cluster.LoadContexts(paths []string) ([]Context, []SourceError)`:
    - directories expand to their non-hidden regular files, sorted;
    - IDs are deduplicated as `<name>@<basename>`;
    - output is ordered by source order, then context name.
  - `cluster.RESTConfigFor(c Context) (*rest.Config, error)`, using `clientcmd.NewNonInteractiveClientConfig` on that file and context.

- [ ] **Step 1: Write failing tests:**
  - `TestLoadContextsDedupesIDs`: IDs are `dev`, `prod`, `dev@b.yaml`.
  - `TestLoadContextsExpandsFolderSkipsHidden`
  - `TestLoadContextsMalformedIsSourceErrorOnly`: `bad.yaml` gives one SourceError with code `invalid`, and the other contexts still load.
  - `TestDefaultSourcesHonoursKUBECONFIG`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** using `clientcmd.LoadFromFile`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(cluster): load contexts from kubeconfig files and folders`

---

### Task 4: Connection manager and health

**Files:**
- Create: `internal/cluster/manager.go`, `internal/cluster/health.go`
- Test: `internal/cluster/manager_test.go` (uses `httptest.Server` as the API server)

**Interfaces:**
- Consumes: `Context`, `LoadContexts`, `RESTConfigFor` (Task 3); `config.Config` (Task 2); `event.Emitter`.
- Produces:
  - `type State string` with `Connecting="connecting"`, `Ready="ready"`, `Degraded="degraded"`, `Unreachable="unreachable"`, `AuthExpired="auth_expired"`, `Disconnected="disconnected"`.
  - `type Info struct{ ID, Name, Server, DefaultNamespace, File string; State State; Message string; Tags config.ClusterTags; Invalid bool }`
  - `type Conn struct{ ID string; REST *rest.Config; Dynamic dynamic.Interface; Kube kubernetes.Interface; Metadata metadata.Interface }`
  - `cluster.NewManager(cfg *config.Config, sources []string, emit event.Emitter, opts ManagerOptions) *Manager`, where `ManagerOptions{ ProbeTimeout time.Duration /*5s*/; BackoffMin, BackoffMax time.Duration /*1s,60s*/; Clock clock.Clock; Connector func(Context) (*Conn, error) /*nil = real clients + probe; tests inject a stub*/ }`.
  - `(*Manager).List() []Info`
  - `(*Manager).Connect(ctx, id string) (*Conn, error)`: idempotent; returns the existing connection when Ready.
  - `(*Manager).Get(id string) (*Conn, bool)`
  - `(*Manager).MarkDegraded(id, msg string)`
  - `(*Manager).Reload()`: re-reads the sources, keeps existing connections whose context is unchanged, and drops removed ones.
  - `(*Manager).Close()`
  - Emits `event.Event{Type:"cluster-state", Cluster: &Info}` on every state change.
  - `health.go`: `probe(ctx, rest *rest.Config, timeout) error` (GET `/version`); `classify(err) (State, string)`.

- [ ] **Step 1: Write failing tests:**
  - `TestConnectReady`: httptest returns `/version` 200, so state goes `connecting` → `ready`, and two `cluster-state` events are emitted.
  - `TestHealth401IsAuthExpired`
  - `TestHealthExecPluginFailureIsAuthExpired`: kubeconfig `exec` points at `/bin/false`.
  - `TestProbeTimeoutIsUnreachable`: the handler sleeps 10s, the probe timeout is 200ms, and `Connect` returns within 1s with `unreachable`.
  - `TestReconnectBackoffDoublesToMax`: with a fake clock, the scheduled retries are 1s, 2s, 4s… capped at 60s.
  - `TestConnectDoesNotBlockOtherClusters`: one hanging and one healthy server; the healthy one is Ready while the other is still probing.
  - `TestTagsAppearInInfo`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** Use one mutex-guarded map of per-cluster state and a goroutine per connect. Retry backoff applies only to `unreachable`; `auth_expired` waits for an explicit `Connect`.
- [ ] **Step 4: Run** `go test -race ./internal/cluster/` → PASS.
- [ ] **Step 5: Commit** `feat(cluster): connection manager with health states and backoff`

---

### Task 5: Kubeconfig file watching

**Files:**
- Create: `internal/cluster/watch.go`
- Test: `internal/cluster/watch_test.go`

**Interfaces:**
- Consumes: `(*Manager).Reload` (Task 4).
- Produces: `(*Manager).Watch(ctx context.Context) error`. It watches every source file and folder, plus the parent directories, so editors that save by rename are caught. A 300ms debounce triggers `Reload()`, and then a `cluster-state` event is emitted for each added or removed cluster (removed clusters get `State: disconnected`).

- [ ] **Step 1: Write failing tests:**
  - `TestWatcherPicksUpNewContext`: append a context to a temp kubeconfig; within 2s `List()` contains it.
  - `TestWatcherMalformedFileKeepsOtherSources`: two sources, then corrupt one; contexts from the other remain, and the corrupted source's entries show `Invalid=true`.
  - `TestWatcherDebounces`: five writes in 100ms produce one reload (count it through a test hook `reloadCount`).
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement** with fsnotify.
- [ ] **Step 4: Run** `go test -race ./internal/cluster/` → PASS.
- [ ] **Step 5: Commit** `feat(cluster): reload contexts when kubeconfig files change`

---

### Task 6: Discovery registry

**Files:**
- Create: `internal/resources/registry.go`
- Test: `internal/resources/registry_test.go` (uses `discovery/fake`)

**Interfaces:**
- Produces:
  - `type GVR struct{ Group, Version, Resource string }` (JSON-friendly), with `ToSchema()` and `FromSchema()`.
  - `type ResourceType struct{ GVR GVR; Kind string; Namespaced bool; Verbs []string; Category string; Columns []ColumnHeader }`
  - `type ColumnHeader struct{ Name, Type string }`
  - `resources.Discover(d discovery.DiscoveryInterface, crds []*unstructured.Unstructured) ([]ResourceType, error)`:
    - uses `ServerPreferredResources`;
    - partial discovery failures (`*discovery.ErrGroupDiscoveryFailed`) keep the groups that did resolve;
    - skips subresources (names containing `/`);
    - keeps only types with both `list` and `watch`.
  - `resources.Category(group, kind string, isCRD bool) string`, returning one of `Workloads`, `Config`, `Network`, `Storage`, `Access Control`, `Cluster`, `Custom Resources`, `Other`.

- [ ] **Step 1: Write failing tests:**
  - `TestDiscoverSkipsSubresourcesAndUnwatchable`
  - `TestDiscoverPartialFailureKeepsResolvedGroups`
  - `TestCategoryMapping`: table with pods → Workloads, configmaps → Config, ingresses → Network, persistentvolumeclaims → Storage, roles → Access Control, nodes → Cluster, a CRD kind → Custom Resources.
  - `TestDiscoverAttachesColumns`: a Pod type's `Columns` match Task 7's builtin pod headers. Write this test after Task 7 exists; it is part of Task 7 Step 1.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(resources): discovery registry with categories`

---

### Task 7: Columns and status

**Files:**
- Create: `internal/resources/columns.go`, `internal/resources/status.go`
- Test: `internal/resources/columns_test.go`, `internal/resources/status_test.go`, plus fixtures `internal/resources/testdata/*.yaml` (pods in each state, node, deployment, CRD with printer columns).

**Interfaces:**
- Consumes: `ResourceType`, `GVR` (Task 6).
- Produces:
  - `type ColumnDef struct{ Header ColumnHeader; Value func(*unstructured.Unstructured) string }`
  - `resources.ColumnsFor(gk schema.GroupKind, crd *unstructured.Unstructured) []ColumnDef`: excludes Name, Namespace and Age, which are fixed row fields.
  - `resources.Status(u *unstructured.Unstructured) string`, returning `ok|warn|error|pending`.
  - `resources.PodPhaseText(u) string`: kubectl-equivalent STATUS text.
- Builtin columns, which must match these header names exactly:
  - Pod: `Ready`, `Status`, `Restarts`, `Node`
  - Deployment: `Ready`, `Up-to-date`, `Available`
  - StatefulSet: `Ready`
  - DaemonSet: `Desired`, `Current`, `Ready`
  - ReplicaSet: `Desired`, `Current`, `Ready`
  - Job: `Completions`, `Duration`
  - CronJob: `Schedule`, `Suspend`, `Active`, `Last Schedule`
  - Service: `Type`, `Cluster-IP`, `Ports`
  - Ingress: `Class`, `Hosts`
  - ConfigMap: `Data`
  - Node: `Status`, `Roles`, `Version`, `GPUs` (allocatable `nvidia.com/gpu`, empty if none)
  - Namespace: `Status`
  - PVC: `Status`, `Volume`, `Capacity`, `StorageClass`
  - PV: `Capacity`, `Status`, `Claim`, `StorageClass`
  - Event: `Type`, `Reason`, `Object`, `Message`, `Count`
  - Secret: none (metadata only)
  - CRD types: `additionalPrinterColumns` of the served version, excluding `Age`, evaluated with `k8s.io/client-go/util/jsonpath`.
- Status rules:
  - Pod `error`: status text in {CrashLoopBackOff, Error, ImagePullBackOff, ErrImagePull, OOMKilled, Failed, Evicted, CreateContainerConfigError}.
  - Pod `pending`: Pending, ContainerCreating, PodInitializing, `Init:*`, Terminating.
  - Pod `warn`: Running with fewer than all containers ready.
  - Node: `error` if NotReady or Unknown; `warn` if `spec.unschedulable` (status text gets `,SchedulingDisabled`).
  - Deployment, StatefulSet and DaemonSet: `warn` if ready < desired.
  - Any other kind with `status.conditions[type=Ready].status=="False"`: `error`; otherwise `ok`.

- [ ] **Step 1: Write failing tests:**
  - `TestPodColumnsCrashLoop`: Status `CrashLoopBackOff`, Restarts `7`, Ready `0/1`.
  - `TestPodStatusInitWaiting`: `Init:ImagePullBackOff`, status `error`.
  - `TestPodTerminating`
  - `TestNodeSchedulingDisabledAndGPUs`: Status `Ready,SchedulingDisabled`, GPUs `8`, status `warn`.
  - `TestDeploymentWarnWhenUnderReplicated`
  - `TestCRDPrinterColumns`: values from the fixture CRD.
  - `TestCRDColumnBadJSONPathIsEmpty`: a column with `{.status[` and a column for a missing field both give `""`, with no panic.
  - `TestDiscoverAttachesColumns` (from Task 6).
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** Compile each JSONPath once per ColumnDef. A compile error makes that column always return `""`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(resources): builtin and CRD printer columns with status classification`

---

### Task 8: Informer cache manager

**Files:**
- Create: `internal/cache/manager.go`, `internal/cache/transform.go`
- Test: `internal/cache/manager_test.go`, `internal/cache/transform_test.go`

**Interfaces:**
- Consumes: `cluster.Conn` (Task 4); `resources.GVR` (Task 6).
- Produces:
  - `type Key struct{ Cluster string; GVR resources.GVR; Namespace string }`, where `""` means cluster-wide.
  - `cache.NewManager(conns func(id string) (*cluster.Conn, bool), opts Options) *Manager`, where `Options{ Grace time.Duration /*60s*/; Clock clock.WithTicker }`.
  - `(*Manager).Acquire(ctx, k Key) (*Handle, error)`: starts the informer on first acquire and waits for sync, bounded by ctx. Errors are `apierr`-mapped.
  - `(*Handle).Store() toolscache.Store`
  - `(*Handle).AddHandler(h toolscache.ResourceEventHandler) (remove func())`
  - `(*Handle).Release()`: decrements the count; at 0, starts the grace timer.
  - `(*Manager).ActiveCount() int`
  - `(*Manager).Shutdown()`
  - Secrets (`""/v1/secrets`) use `metadatainformer.NewFilteredMetadataInformer`; everything else uses `dynamicinformer.NewFilteredDynamicInformer`. Both get `StripTransform`.
  - `cache.StripTransform(obj any) (any, error)`

- [ ] **Step 1: Write failing tests:**
  - `TestAcquireSharesInformer`: two acquires on the same Key give `ActiveCount()==1`.
  - `TestReleaseStartsGraceThenStops`: with a fake clock, release, step 59s → still active, step 2s → `ActiveCount()==0`.
  - `TestReacquireWithinGraceCancelsTimer`
  - `TestSecretsUseMetadataInformer`: the stored object is `*metav1.PartialObjectMetadata` and has no `data`.
  - `TestStripTransformRemovesManagedFieldsAndLastApplied`
  - `TestAcquireUnknownClusterIsUnreachable`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** Use `dynamic/fake` and `metadata/fake` in the tests.
- [ ] **Step 4: Run** `go test -race ./internal/cache/` → PASS.
- [ ] **Step 5: Commit** `feat(cache): ref-counted dynamic informers with idle grace and strip transform`

---

### Task 9: Scope selection (SelfSubjectAccessReview)

**Files:**
- Create: `internal/cache/scope.go`
- Test: `internal/cache/scope_test.go` (uses `kubernetes/fake` with an SSAR reactor)

**Interfaces:**
- Produces: `cache.Scopes(ctx, kube kubernetes.Interface, gvr resources.GVR, namespaced bool, namespaces []string) ([]string, error)`.
  - Cluster-scoped kinds → `[""]`.
  - If `list` and `watch` are both allowed cluster-wide → `[""]`, even when specific namespaces were requested, because one shared informer serves every filter.
  - Otherwise, if namespaces were given → those namespaces that pass a per-namespace SSAR check; if none pass → `forbidden`.
  - If no namespaces were given → `forbidden` with the message `"no cluster-wide access to <resource>; select a namespace"`.

- [ ] **Step 1: Write failing tests:**
  - `TestScopeClusterWideAllowed`
  - `TestScopeFallsBackToPermittedNamespaces`
  - `TestScopeAllNamespacesDeniedIsForbidden` (checks the message text)
  - `TestScopeClusterScopedKind`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(cache): choose informer scope from SelfSubjectAccessReview`

---

### Task 10: Stream query, filter and coalescer

**Files:**
- Create: `internal/stream/query.go`, `internal/stream/coalesce.go`
- Test: `internal/stream/query_test.go`, `internal/stream/coalesce_test.go`

**Interfaces:**
- Produces:
  - `type Query struct{ Clusters []string; GVR resources.GVR; Namespaces []string; LabelSelector, Search string }`
  - `type Row struct{ Key, UID, Cluster, Namespace, Name, ResourceVersion string; Cells []string; Status string; CreatedAt time.Time; Labels map[string]string }`, where `Key = Cluster + "/" + UID`.
  - `stream.BuildRow(cluster string, u *unstructured.Unstructured, cols []resources.ColumnDef) Row`. It also accepts PartialObjectMetadata, converting it to unstructured first.
  - `stream.Matcher(q Query) (func(Row) bool, error)`:
    - a bad label selector is `invalid`;
    - the namespace set applies only to namespaced rows;
    - search is a case-insensitive substring match against name, namespace, `k=v` labels and cells.
  - `type Coalescer struct`, with `NewCoalescer(limit int)`:
    - `Add(Row)`, `Update(Row)`, `Remove(key string)`;
    - `Flush() (added, updated []Row, removed []string, overflow bool)`.
    - Rules: Add then Update → added (latest state). Add then Remove → nothing. Update then Remove → removed. Over `limit` distinct keys → `overflow=true`, and the pending set is cleared.

- [ ] **Step 1: Write failing tests:**
  - `TestMatcherSearchAcrossFields`
  - `TestMatcherBadSelectorInvalid`
  - `TestMatcherNamespaceSetIgnoresClusterScoped`
  - `TestCoalesceAddUpdateIsAdd`
  - `TestCoalesceAddRemoveCancels`
  - `TestCoalesceUpdateRemoveIsRemove`
  - `TestCoalesceOverflow` (limit 3, then 4 keys)
  - `TestBuildRowFromMetadata`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(stream): query matcher, row builder and change coalescer`

---

### Task 11: Subscription hub

**Files:**
- Create: `internal/stream/hub.go`
- Test: `internal/stream/hub_test.go`

**Interfaces:**
- Consumes:
  - `cache.Manager.Acquire` and `Handle` (Task 8);
  - `cache.Scopes` (Task 9);
  - `resources.ColumnsFor` (Task 7), via `ColumnSource`;
  - `Matcher`, `BuildRow`, `Coalescer` (Task 10);
  - `event.Emitter`.
- Produces:
  - `type ColumnSource func(cluster string, gvr resources.GVR) (rt resources.ResourceType, cols []resources.ColumnDef, err error)`
  - `type KubeSource func(cluster string) (kubernetes.Interface, bool)`
  - `stream.NewHub(c *cache.Manager, cols ColumnSource, kube KubeSource, emit event.Emitter, opts HubOptions) *Hub`, where `HubOptions{ Batch time.Duration /*150ms*/; QueueLimit int /*2000*/; Clock clock.WithTicker }`.
  - `(*Hub).Subscribe(ctx, q Query) (string, error)`:
    - acquires one handle per (cluster, scope);
    - emits `snapshot` with `Columns` (Name, then Namespace if namespaced, then the type's columns; Age is client-side from `CreatedAt`) and `Rows`;
    - emits `delta` once per batch window if anything is pending;
    - emits `resync` (a full snapshot) on overflow.
  - `(*Hub).SubscribeObject(ctx, ref ObjectRef) (string, error)`: emits `object` with the full stripped object (`map[string]any`) on add and update, and `object-deleted` on delete. `type ObjectRef struct{ Cluster string; GVR resources.GVR; Namespace, Name string }`.
  - `(*Hub).Unsubscribe(id string) error`: releases the handles; unknown id → `not_found`.
  - `(*Hub).Count() int`
  - `(*Hub).Close()`

- [ ] **Step 1: Write failing tests** (fake dynamic client, fake clock, an emitter that records events):
  - `TestSubscribeEmitsSnapshotThenBatchedDelta`: create 3 pods → one snapshot; then 50 updates inside one window → exactly one `delta`.
  - `TestDeltaRespectsFilter`: an update to a pod outside the label selector is not emitted.
  - `TestOverflowEmitsResync`: QueueLimit 5, then 10 changes in a window → one `resync`.
  - `TestMultiClusterMergedWithClusterKey`: two clusters; row keys are prefixed with the cluster.
  - `TestUnsubscribeReleasesHandles`: `cache.ActiveCount()` drops to 0 after the grace period.
  - `TestObjectSubscriptionEmitsDeleted`
  - `TestSubscribeForbiddenScopePropagates`: the scope error code `forbidden` comes back from `Subscribe`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** Use one goroutine per subscription with a ticker at `Batch`, and handler callbacks feeding the subscription's Coalescer under its mutex.
- [ ] **Step 4: Run** `go test -race ./internal/stream/` → PASS.
- [ ] **Step 5: Commit** `feat(stream): subscription hub with snapshots, batched deltas and resync`

---

### Task 12: Audit log

**Files:**
- Create: `internal/audit/audit.go`
- Test: `internal/audit/audit_test.go`

**Interfaces:**
- Produces:
  - `type Entry struct{ TS time.Time \`json:"ts"\`; User, Cluster, Verb, Group, Version, Resource, Namespace, Name, Result string; Error string \`json:"error,omitempty"\` }`, where `Result` is `ok` or `error`.
  - `type Logger interface{ Record(Entry) error }`
  - `audit.NewFileLogger(path string) (*FileLogger, error)`: opens with `O_APPEND|O_CREATE|O_WRONLY` and mode `0600`. Writes are mutex-serialised, one JSON object per line.
  - `audit.CurrentUser() string`: the OS username.

- [ ] **Step 1: Write failing tests:**
  - `TestRecordAppendsJSONL` (two records → two parseable lines)
  - `TestFileMode0600`
  - `TestConcurrentRecordsNotInterleaved` (100 goroutines → 100 valid lines)
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/audit/` → PASS.
- [ ] **Step 5: Commit** `feat(audit): append-only JSONL audit logger`

---

### Task 13: Session registry

**Files:**
- Create: `internal/ops/session.go`
- Test: `internal/ops/session_test.go`

**Interfaces:**
- Produces:
  - `type Session struct{ ID, Kind string; Input func([]byte) error; Resize func(cols, rows uint16) error; cancel context.CancelFunc }`, where Kind is `logs` or `exec`.
  - `ops.NewRegistry(emit event.Emitter) *Registry`
  - `(*Registry).Start(parent context.Context, kind string, run func(ctx context.Context, s *Session) error) string`:
    - generates the ID;
    - runs `run` in a goroutine;
    - when `run` returns, removes the session and emits `session-closed` with `Error` set if `run` returned a non-nil, non-`context.Canceled` error.
  - `(*Registry).Input(id string, b []byte) error`: unknown id → `not_found`; a session with no Input → `invalid`.
  - `(*Registry).Resize(id, cols, rows) error`
  - `(*Registry).Close(id) error`
  - `(*Registry).CloseAll()`
  - `(*Registry).Count() int`

- [ ] **Step 1: Write failing tests:**
  - `TestStartRunsAndClosesWithEvent`
  - `TestCloseCancelsContext`
  - `TestInputUnknownIsNotFound`
  - `TestRunErrorReportedOnClosed`
  - `TestCanceledIsNotAnError`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/ops/` → PASS.
- [ ] **Step 5: Commit** `feat(ops): session registry with lifecycle events`

---

### Task 14: Log streaming

**Files:**
- Create: `internal/ops/logs.go`
- Test: `internal/ops/logs_test.go`

**Interfaces:**
- Consumes: `Registry` (Task 13).
- Produces:
  - `type LogsRequest struct{ Cluster, Namespace, Pod, Container string; Follow, Previous, Timestamps bool; TailLines, SinceSeconds *int64 }`
  - `ops.StreamLogs(ctx, kube kubernetes.Interface, req LogsRequest, emitLines func([]string), opts LogOptions) error`, where `LogOptions{ FlushInterval time.Duration /*50ms*/; MaxBatch int /*500*/; Clock clock.WithTicker }`. It reads `GetLogs(...).Stream`, splits lines with a `bufio.Scanner` using a 1 MiB max token (longer lines are truncated with a `…[truncated]` suffix), and flushes on interval or when the batch is full.
  - API errors → `apierr.FromK8s` (400 → `invalid`).
  - Core wires `emitLines` to emit `session-data` with `Lines`.

- [ ] **Step 1: Write failing tests** (feed an `io.Reader` through a small seam `logStream func(ctx) (io.ReadCloser, error)`, so tests don't depend on the fake clientset's fixed "fake logs" body):
  - `TestLogsFlushOnMaxBatch` (1,200 lines → batches of 500, 500, 200)
  - `TestLogsFlushOnInterval` (3 lines, then the clock steps 50ms → one batch)
  - `TestLogsLongLineTruncated`
  - `TestLogsAPIErrorSurfacesAsInvalid` (the stream opener returns `apierrors.NewBadRequest("container not started")` → code `invalid`, and the message keeps the API text)
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** `feat(ops): batched pod log streaming`

---

### Task 15: Exec

**Files:**
- Create: `internal/ops/exec.go`
- Test: `internal/ops/exec_test.go`

**Interfaces:**
- Produces:
  - `type ExecRequest struct{ Cluster, Namespace, Pod, Container string; Command []string }`. An empty Command means try `/bin/bash`, then fall back to `/bin/sh` if bash isn't found (the exit or stream error mentions `not found` or `no such file`).
  - `ops.Exec(ctx, rest *rest.Config, kube kubernetes.Interface, req ExecRequest, s *Session, out func([]byte)) error`:
    - builds the request with `TTY:true, Stdin:true, Stdout:true, Stderr:false`;
    - executor = `remotecommand.NewFallbackExecutor(wsExec, spdyExec, httpstream.IsUpgradeFailure)`;
    - sets `s.Input` (writes to an `io.Pipe`) and `s.Resize` (pushes to a `TerminalSizeQueue` channel of size 1, dropping stale sizes);
    - `out` receives stdout chunks.
  - A seam, `type executorFactory func(*rest.Config, string, *url.URL) (remotecommand.Executor, error)`, so tests can inject a fake executor.

- [ ] **Step 1: Write failing tests** with a fake executor:
  - `TestExecWiresStdinAndStdout` (input `ls\n` reaches the executor's stdin, and its stdout reaches `out`)
  - `TestExecResizeDeliversLatestSize`
  - `TestExecFallsBackToSh` (the first call fails with `exec: "/bin/bash": no such file`, the second is made with `/bin/sh`)
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/ops/` → PASS.
- [ ] **Step 5: Commit** `feat(ops): pod exec with websocket/spdy fallback and resize`

---

### Task 16: Core API

**Files:**
- Create: `internal/core/api.go`, `internal/core/core.go`
- Test: `internal/core/core_test.go`

**Interfaces:**
- Consumes: Tasks 2–15.
- Produces: `api.go`:

```go
type API interface {
    ListClusters(ctx context.Context) ([]cluster.Info, error)
    ConnectCluster(ctx context.Context, id string) error
    SetClusterTags(ctx context.Context, id string, tags config.ClusterTags) error
    ListResourceTypes(ctx context.Context, clusterID string) ([]resources.ResourceType, error)
    Subscribe(ctx context.Context, q stream.Query) (string, error)
    SubscribeObject(ctx context.Context, ref stream.ObjectRef) (string, error)
    Unsubscribe(ctx context.Context, id string) error
    Get(ctx context.Context, ref stream.ObjectRef, opts GetOptions) (*Object, error)
    Events(ctx context.Context, ref stream.ObjectRef) ([]EventItem, error)
    Apply(ctx context.Context, ref stream.ObjectRef, yaml string, resourceVersion string) (*Object, error)
    Delete(ctx context.Context, ref stream.ObjectRef, opts DeleteOptions) error
    OpenLogs(ctx context.Context, req ops.LogsRequest) (string, error)
    OpenExec(ctx context.Context, req ops.ExecRequest) (string, error)
    SessionInput(ctx context.Context, id string, data string) error
    SessionResize(ctx context.Context, id string, cols, rows uint16) error
    CloseSession(ctx context.Context, id string) error
    Debug(ctx context.Context) (DebugInfo, error)
}
type GetOptions struct{ RevealSecret bool }
type DeleteOptions struct{ Confirm string }
type Object struct{ Ref stream.ObjectRef; YAML string; ResourceVersion string; Kind string }
type EventItem struct{ Type, Reason, Message, Source string; Count int32; LastSeen time.Time }
type DebugInfo struct{ ActiveInformers, Subscriptions, Sessions int }
```

- `core.New(deps Deps) *Core`, where `Deps{ Config *config.Config; ConfigDir string; Clusters *cluster.Manager; Cache *cache.Manager; Hub *stream.Hub; Sessions *ops.Registry; Audit audit.Logger; Emit event.Emitter }`.
- `core.Bootstrap(ctx, emit event.Emitter) (*Core, func(), error)` builds every dependency with production defaults and starts the kubeconfig watcher; the returned func shuts everything down.
- Rules core must enforce:
  - `ListResourceTypes` caches per cluster, and is invalidated when the CRD informer (`apiextensions.k8s.io/v1/customresourcedefinitions`, acquired on first call) sees an add, update or delete.
  - `Get` strips managedFields. For Secrets, the `data`/`stringData` values are replaced with `"***"` unless `RevealSecret` is set.
  - `Apply` and `Delete` on a `ReadOnly` cluster → `forbidden` (message `cluster is read-only`). `Delete` on a `Production` cluster with `Confirm != Name` → `invalid` (`type the object name to confirm`).
  - `Apply`:
    - parses YAML into unstructured;
    - rejects a kind/name/namespace that doesn't match `ref` with `invalid`;
    - sets `metadata.resourceVersion = resourceVersion`;
    - sends a dynamic `Update`;
    - 409 → `conflict`.
  - `Events` lists core/v1 Events with field selector `involvedObject.uid=<uid>`, sorted by LastSeen descending, limit 100.
  - Every Apply, Delete and OpenExec records an `audit.Entry` (`Result` and `Error` reflect the outcome). OpenLogs is not audited.
  - `SessionInput` takes the data as a UTF-8 string, so the Wails JSON boundary needs no base64.

- [ ] **Step 1: Write failing tests** (fake dynamic and kube clients behind a test `cluster.Manager` built with a stub connector; an in-memory `audit.Logger`):
  - `TestApplyReadOnlyForbiddenAndAudited`
  - `TestDeleteProductionRequiresConfirm`
  - `TestApplyRejectsKindMismatch`
  - `TestGetMasksSecretUnlessRevealed`
  - `TestEventsSortedNewestFirst`
  - `TestOpenExecAudited`
  - `TestListResourceTypesInvalidatesOnCRDChange`
  - `TestDebugCounts`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.** Tests build `cluster.Manager` with `ManagerOptions.Connector` (Task 4) returning fake clients. `Bootstrap` sets `KUBE_FEATURE_WatchListClient=true` unless the user has already set it.
- [ ] **Step 4: Run** `go test -race ./internal/...` → PASS.
- [ ] **Step 5: Commit** `feat(core): API facade with read-only, production and audit guards`

---

### Task 17: envtest integration suite and performance benchmark

**Files:**
- Create: `test/envtest/suite_test.go`, `test/envtest/lifecycle_test.go`, `test/envtest/rbac_test.go`, `test/envtest/conflict_test.go`, `test/envtest/perf_test.go` (`//go:build perf`)
- Modify: `Makefile` (`envtest-assets` runs `go run sigs.k8s.io/controller-runtime/tools/setup-envtest@latest use 1.37.x -p path`, which sets `KUBEBUILDER_ASSETS`)

**Interfaces:**
- Consumes: `core.New`, and Deps built against the envtest `rest.Config`, with a kubeconfig written to a temp dir so `cluster.Manager` loads it the real way.

- [ ] **Step 1: Write the tests:**
  - `TestEnvtestSubscribePodsSnapshotAndDelta`: create a namespace and 3 pods → snapshot of 3; patch a label → delta within 1s.
  - `TestEnvtestInformerStopsAfterGrace`: Grace 500ms; unsubscribe → `Debug().ActiveInformers==0` within 2s.
  - `TestEnvtestCRDDiscoveryRefresh`: install a CRD → `ListResourceTypes` includes it within 5s, with its printer columns.
  - `TestEnvtestApplyConflict`: Get → modify on the server out of band → Apply with the old RV → code `conflict`.
  - `TestEnvtestNamespaceScopedUser`:
    - `env.AddUser` with a Role in namespace `team-a` only;
    - subscribing to pods with no namespaces → `forbidden`, with the "select a namespace" message;
    - subscribing with `[team-a]` → succeeds.
  - `TestEnvtestReadOnlyRejectsDelete`
  - `BenchmarkSnapshot10kPods` (perf tag):
    - create 10,000 pods across 20 namespaces;
    - assert the first all-namespace snapshot arrives in < 1s once the informer is warm;
    - assert `runtime.ReadMemStats` HeapInuse is < 300 MB after the snapshot;
    - log the timings.
- [ ] **Step 2: Run** `make test-envtest` → PASS. Run `make perf` → PASS within the limits. Record the numbers in the commit message.
- [ ] **Step 3: Commit** `test: envtest integration suite and 10k-pod snapshot benchmark`

---

### Task 18: Desktop shell — Wails adapter, web embed, frontend scaffold, cluster rail

**Files:**
- Create: `internal/transport/wails/app.go`, `cmd/spar/main.go`, `cmd/spar/wails.json`, `web/embed.go`
- Create: the `web/` Vite React-TS app: `package.json`, `vite.config.ts`, `tsconfig.json`, `index.html`, `src/main.tsx`, `src/app/AppShell.tsx`, `src/transport/types.ts`, `src/transport/transport.ts`, `src/transport/wails.ts`, `src/features/clusters/ClusterRail.tsx`, `src/features/clusters/clusterStore.ts`, `src/styles.css` (Tailwind v4 + shadcn tokens, light/dark).
- Test: `internal/transport/wails/app_test.go`, `web/src/transport/wails.test.ts`, `web/src/features/clusters/ClusterRail.test.tsx`

**Interfaces:**
- Consumes: `core.API`, `core.Bootstrap` (Task 16).
- Produces:
  - `wails.App` has `Startup(ctx)` / `Shutdown(ctx)` plus one exported method per `core.API` method with the same name and arguments, without the `ctx` parameter, since Wails supplies it.
  - Errors are returned as `errors.New(apierr.As(err).Error())`, i.e. the JSON string.
  - The emitter calls `runtime.EventsEmit(ctx, "spar:event", ev)`.
  - `web.Dist() fs.FS` is `fs.Sub(assets, "dist")`.
  - `wails.json`: `"frontend:dir": "../../web"`, `"frontend:install": "npm ci"`, `"frontend:build": "npm run build"`, `"frontend:dev:watcher": "npm run dev"`, `"frontend:dev:serverUrl": "auto"`, `"wailsjsdir": "../../web/src/wailsjs"`.
  - TS: `interface Transport { call<K extends keyof ApiMethods>(m: K, ...args: Parameters<ApiMethods[K]>): ReturnType<ApiMethods[K]>; onEvent(h: (e: SparEvent) => void): () => void }`, plus `class SparError extends Error { code: ErrorCode }`.
  - `wails.ts` decodes rejected JSON strings into `SparError`. Non-JSON strings become `code: 'internal'`.
  - `types.ts` mirrors `cluster.Info`, `ResourceType`, `Row`, `SparEvent` (a discriminated union on `type`), `ObjectRef`, `Query`, `LogsRequest`, `ExecRequest`, `ErrorCode`.
  - `ClusterRail` lists clusters with a health dot (ready = green, connecting = pulsing, degraded = amber, unreachable/auth_expired = red, disconnected = grey), a red ring for Production, and a lock icon for ReadOnly. Clicking connects, and the store updates from `cluster-state` events.
  - Monaco is bundled via `vite-plugin-monaco-editor` or the `?worker` imports, with `loader.config({ monaco })`. No CDN.

- [ ] **Step 1: Write failing tests:**
  - Go `TestAppErrorsAreJSON`: a forbidden error from a stub API → `err.Error()` parses as `{"code":"forbidden",…}`.
  - TS `wails.test.ts`: a rejected `'{"code":"conflict","message":"x"}'` → `SparError` with code `conflict`; a rejected `'boom'` → `internal`.
  - TS `ClusterRail.test.tsx`: three clusters in different states render the right dot classes; a `cluster-state` event updates a dot.
- [ ] **Step 2: Run** `go test ./internal/transport/...` and `npm --prefix web test` → FAIL.
- [ ] **Step 3: Implement.** Scaffold with `npm create vite@latest web -- --template react-ts`, then add the dependencies listed in the Tech Stack. Initialise shadcn with the components `button dialog input tabs dropdown-menu tooltip command badge scroll-area separator`.
- [ ] **Step 4: Run** the tests → PASS. Run `make dev` → the window opens and your kubeconfig contexts show in the rail. Run `lsof -nP -iTCP -sTCP:LISTEN -a -p $(pgrep -f 'spar')` on a `make build` binary → no listeners.
- [ ] **Step 5: Commit** `feat(desktop): Wails shell, transport layer and cluster rail`

---

### Task 19: Resource sidebar and live table

**Files:**
- Create: `web/src/state/rows.ts`, `web/src/features/resources/ResourceSidebar.tsx`, `web/src/features/resources/ResourceTable.tsx`, `web/src/features/resources/Filters.tsx`, `web/src/features/resources/useSubscription.ts`, `web/src/lib/age.ts`
- Test: `web/src/state/rows.test.ts`, `web/src/lib/age.test.ts`, `web/src/features/resources/ResourceTable.test.tsx`

**Interfaces:**
- Consumes: `Transport`; the `ListResourceTypes`, `Subscribe` and `Unsubscribe` methods; `snapshot`/`delta`/`resync` events.
- Produces:
  - `rows.ts`: `type RowState = { columns: ColumnHeader[]; byKey: Map<string, Row>; order: string[] }` and `applyEvent(s: RowState, e: SparEvent): RowState`. It's pure:
    - `snapshot`/`resync` replace the state;
    - `delta` upserts `added`/`updated` and deletes `removed`;
    - order is kept sorted by the current sort key.
  - **The pane model starts here**, so Task 26 can add splitting without a rewrite:
    - `state/panes.ts`: `type Pane = { id: string; cluster: string; gvr: GVR | null; namespaces: string[]; labelSelector: string; search: string; selection: ObjectRef | null }`.
    - A zustand store `usePanes()` with `panes: Pane[]`, `focused: string` and `update(id, patch)`.
    - Every hook and component in this task takes a `paneId`. Task 19 renders exactly one pane.
  - `useSubscription(q: Query | null): { state: RowState; error: SparError | null }`: subscribes on mount or query change and unsubscribes on cleanup, filtering events by `subId`.
  - `age.ts`: `formatAge(created: Date, now: Date): string`, kubectl style (`45s`, `12m`, `5h`, `3d`, `2y`).
  - `ResourceSidebar` groups `ResourceType` by `Category` in the fixed order Workloads, Config, Network, Storage, Access Control, Cluster, Custom Resources, Other.
  - `ResourceTable`:
    - TanStack Table with Virtual rows;
    - sortable headers and a column-visibility menu;
    - a status colour stripe per row;
    - an Age column that ticks every second;
    - row click → `onSelect(ref)`;
    - multi-select checkbox column (bulk delete is wired in Task 20).
  - `Filters`:
    - a namespace multi-select fed by a `namespaces` subscription; on `forbidden` it falls back to `[cluster.DefaultNamespace]`;
    - label selector input;
    - search input debounced 150ms.
  - A `forbidden` error from Subscribe renders inline as "No permission: <message>".

- [ ] **Step 1: Write failing tests:**
  - `rows.test.ts`: snapshot then delta (add, update, remove) yields the expected `order` and `byKey`; resync replaces the state; an event for another subId is ignored by the hook (test the hook's filter function).
  - `age.test.ts`: the boundaries 59s → `59s`, 60s → `1m`, 25h → `1d`.
  - `ResourceTable.test.tsx`: renders 10,000 rows with fewer than 100 row DOM nodes; header click sorts.
- [ ] **Step 2: Run** `npm --prefix web test` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check with `make dev`: prod-01 Pods across all namespaces scroll smoothly, and the cells change as pods change.
- [ ] **Step 5: Commit** `feat(ui): resource sidebar, filters and virtualised live table`

---

### Task 20: Detail panel, YAML editing, delete guards

**Files:**
- Create: `web/src/features/details/DetailPanel.tsx`, `web/src/features/details/Overview.tsx`, `web/src/features/details/EventsTab.tsx`, `web/src/features/editor/YamlEditor.tsx`, `web/src/features/editor/ConflictDialog.tsx`, `web/src/features/actions/ConfirmDeleteDialog.tsx`, `web/src/features/actions/useClusterGuards.ts`
- Test: `web/src/features/details/DetailPanel.test.tsx`, `web/src/features/actions/ConfirmDeleteDialog.test.tsx`, `web/src/features/editor/ConflictDialog.test.tsx`

**Interfaces:**
- Consumes: `SubscribeObject`, `Get`, `Events`, `Apply`, `Delete`; the `object` and `object-deleted` events; `cluster.Info.Tags`.
- Produces:
  - `DetailPanel` has tabs Overview, YAML and Events, and subscribes to the object while open.
    - On `object-deleted` it shows a banner, "This object was deleted", and disables Save.
    - Overview shows metadata, labels and annotations, `status.conditions` as a table, and the owner references as links.
  - `YamlEditor` uses Monaco in YAML mode.
    - It tracks a dirty flag. When an `object` event arrives while dirty, it shows "Changed on server" instead of overwriting the user's text.
    - Save calls `Apply(ref, text, baseRV)`. A `conflict` error opens the `ConflictDialog`, a Monaco diff editor (left: yours, right: server). Its actions are "Re-apply mine on latest" (Apply with the latest RV) and "Discard mine".
  - `ConfirmDeleteDialog`: on Production clusters, Delete stays disabled until the typed text equals the name. Otherwise it's a simple confirmation. It passes `{ Confirm: typed }`.
  - `useClusterGuards(clusterId)`: returns `{ readOnly, production }`. When `readOnly`, every mutate control is disabled with the tooltip "Cluster is read-only". When `production`, the app shell gets a red accent border.
  - Secrets: YAML shows masked values, and a "Reveal" button re-fetches with `RevealSecret: true`.

- [ ] **Step 1: Write failing tests:**
  - `DetailPanel shows deleted banner` (fire an `object-deleted` event → banner shown, Save disabled)
  - `YamlEditor keeps local edits when server changes` (dirty, then an `object` event → text unchanged, notice shown)
  - `ConflictDialog reapply uses latest resourceVersion`
  - `ConfirmDeleteDialog requires exact name on production`
  - `read-only disables Save and Delete`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check against a kind cluster: edit a ConfigMap; change it with `kubectl` while the editor is dirty → conflict flow; delete with the production tag set.
- [ ] **Step 5: Commit** `feat(ui): detail panel, YAML editor with conflict handling, guarded delete`

---

### Task 21: Bottom dock — logs and terminal

**Files:**
- Create: `web/src/features/dock/Dock.tsx`, `web/src/features/dock/dockStore.ts`, `web/src/features/logs/LogsPane.tsx`, `web/src/features/logs/ringBuffer.ts`, `web/src/features/terminal/TerminalPane.tsx`
- Test: `web/src/features/logs/ringBuffer.test.ts`, `web/src/features/logs/LogsPane.test.tsx`, `web/src/features/dock/dockStore.test.ts`

**Interfaces:**
- Consumes: `OpenLogs`, `OpenExec`, `SessionInput`, `SessionResize`, `CloseSession`; the `session-data` and `session-closed` events.
- Produces:
  - `ringBuffer.ts`: `class RingBuffer<T> { constructor(capacity = 100_000); push(items: T[]): void; toArray(): T[]; get length(): number; clear(): void }`
  - `dockStore`: tabs `{ id, kind: 'logs'|'exec', title, sessionId, ref }`.
    - `openLogs(req)` and `openExec(req)` create a tab and call the API.
    - Closing a tab calls `CloseSession`.
    - Dock height is persisted.
  - `LogsPane`:
    - a virtualised list over the RingBuffer;
    - toolbar: container picker, follow toggle (auto-scroll), previous, timestamps, wrap;
    - search with match highlighting and a regex toggle;
    - "Download" saves the buffer as `<pod>-<container>.log` through a Blob, so no file-system permission is needed;
    - `session-closed` with an error shows the error inline.
  - `TerminalPane`: xterm.js plus the fit addon. `onData` → `SessionInput`. `ResizeObserver` → fit → `SessionResize(cols, rows)`. `session-data` is written to the terminal.

- [ ] **Step 1: Write failing tests:**
  - `ringBuffer keeps last N in order` (capacity 3, push 5 → last 3 in order)
  - `LogsPane filters by regex`
  - `LogsPane shows session-closed error` (code `invalid` message rendered)
  - `dockStore closing tab closes session`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check: follow logs of a busy pod on prod-01; open a shell, run `top`, and resize the window → the layout stays correct.
- [ ] **Step 5: Commit** `feat(ui): dock with log viewer and terminal`

---

### Task 22: Command palette, keyboard, persistence, theme, debug panel

**Files:**
- Create: `web/src/features/palette/CommandPalette.tsx`, `web/src/features/palette/commands.ts`, `web/src/features/keyboard/useKeymap.ts`, `web/src/state/workspace.ts`, `web/src/features/theme/theme.ts`, `web/src/features/debug/DebugPanel.tsx`
- Test: `web/src/features/palette/commands.test.ts`, `web/src/features/keyboard/useKeymap.test.tsx`, `web/src/state/workspace.test.ts`

**Interfaces:**
- Produces:
  - `commands.ts`: `buildCommands(ctx: { clusters: Info[]; types: ResourceType[]; rows: Row[]; selection?: ObjectRef; guards }): Command[]`, where `type Command = { id: string; title: string; group: 'Clusters'|'Resources'|'Objects'|'Actions'; keywords: string[]; run(): void; disabled?: string }`. Command groups:
    - switch/connect cluster;
    - go to any resource type;
    - jump to any object in the loaded rows;
    - actions on the selection: Edit YAML, Logs, Shell, Delete, Reveal secret.
    - Mutating actions are `disabled` with a reason on read-only clusters.
  - `CommandPalette`: cmdk dialog on ⌘K / Ctrl+K, with fuzzy match over title and keywords.
  - `useKeymap`: `j`/`k` move the selection, `enter` opens details, `e` edits, `l` logs, `s` shell, `ctrl+d` deletes, `/` focuses search, `esc` closes the panel. Bindings are ignored while focus is in an input, Monaco or xterm. Every binding also appears in the palette with its shortcut.
  - `workspace.ts`: persists `{ panes (from state/panes.ts), focusedPane, liveClusters, filters per type, openDetail, dockTabs (without sessions), theme }` to `localStorage` under the key `spar.workspace.v1` and restores them on launch. Dock tabs reopen as "Reconnect" placeholders, never as automatic sessions.
  - `theme.ts`: `light | dark | system`, using `matchMedia` and the `.dark` class.
  - `DebugPanel`: toggled with ⌘⇧D; polls `Debug()` every 2s and shows active informers, subscriptions and sessions.

- [ ] **Step 1: Write failing tests:**
  - `buildCommands disables mutations on read-only`
  - `buildCommands includes object jump entries`
  - `useKeymap ignores keys inside inputs`
  - `workspace round-trips and ignores corrupt storage` (corrupt JSON → defaults, no throw)
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check: drive the whole flow from the keyboard only. Close views, wait 60s, and confirm DebugPanel shows the informers dropping (acceptance criterion 7).
- [ ] **Step 5: Commit** `feat(ui): command palette, keymap, workspace persistence, theme and debug panel`

---

### Task 23: kind e2e, Playwright smoke, CI, developer docs

**Files:**
- Create: `test/e2e/e2e_test.go` (`//go:build e2e`), `test/e2e/kind.yaml`, `web/playwright.config.ts`, `web/e2e/smoke.spec.ts`, `.github/workflows/ci.yml`
- Modify: `README.md` (replace "Not yet scaffolded" with a Development section: prerequisites `go 1.27`, `node 26`, `wails v2.17.0` via `go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.0`, and the Linux packages `libgtk-3-dev libwebkit2gtk-4.1-dev`; the Make targets; how to run envtest, e2e and perf).

**Interfaces:**
- Consumes: the whole stack.

- [ ] **Step 1: Write the e2e tests (Go, against kind):**
  - `TestE2ELogsFollow`: a busybox pod echoing a counter → `session-data` lines arrive in increasing order.
  - `TestE2EExecEcho`: exec `/bin/sh`, send `echo spar-ok\n` → the output contains `spar-ok`; `CloseSession` → `session-closed` without an error.
  - `TestE2EExecBashFallback`: busybox has no bash → falls back to `/bin/sh`.
- [ ] **Step 2: Write the Playwright smoke test** `smoke.spec.ts`, run against `wails dev` at `http://localhost:34115` with `KUBECONFIG` pointing at kind. It checks that:
  - the cluster appears and becomes ready;
  - Pods in `default` lists the busybox pod;
  - opening it shows Overview, YAML and Events;
  - opening Logs shows lines;
  - ⌘K → "Pods" navigates.
- [ ] **Step 3: Write CI** `ci.yml`:
  - Job `go`: `make lint test test-envtest` on ubuntu.
  - Job `web`: `npm ci && npm test && npm run build`.
  - Job `e2e`: `helm/kind-action` then `make test-e2e`.
  - Job `build`: matrix of macos-latest, ubuntu-latest (with `-tags webkit2_41`) and windows-latest running `wails build`; artefacts uploaded.
- [ ] **Step 4: Run locally:**
  - `kind create cluster --config test/e2e/kind.yaml && make test-e2e` → PASS.
  - `npx --prefix web playwright test` → PASS.
  - Push the branch; the CI run is green.
- [ ] **Step 5: Phase 1 acceptance walkthrough** (spec §11.1, criteria 1–13) against your real kubeconfig. Record the result of each criterion in the PR description.
- [ ] **Step 6: Commit** `test: kind e2e, playwright smoke and CI; docs: development guide`

---

### Task 24: Accelerator model, GPU columns and resource summaries (backend)

Runs after Task 16. Spec §4.9.

**Files:**
- Create: `internal/resources/accelerator.go`, `internal/resources/accelerator_test.go`, and fixtures under `internal/resources/testdata/`: `node_h100.yaml`, `node_l40s.yaml`, `node_b200_gfd.yaml`, `node_mig_mixed.yaml`, `node_amd_mi300.yaml`, `node_vendor_only.yaml`, `pod_gpu.yaml`
- Create: `internal/core/resources_summary.go`, `internal/core/resources_summary_test.go`
- Modify: `internal/resources/columns_builtin.go` (Node and Pod columns), `internal/stream/query.go` (`Row.Accelerator`), `internal/core/api.go` (two methods)

**Interfaces:**
- Produces:
  - `type Accelerator struct{ Vendor, Family, Product string; MemoryMiB int64; MIG bool; Resource string; Count, Allocatable int64 }`, with JSON `vendor, family, product, memoryMiB, mig, resource, count, allocatable`. `Vendor` is one of `nvidia|amd|intel|habana|google|aws`.
  - `resources.AcceleratorResources` is the single table of accelerator resource names from spec §4.9. `IsAccelerator(name string) bool` covers the `nvidia.com/mig-` prefix.
  - `resources.NodeAccelerator(u *unstructured.Unstructured) *Accelerator` returns nil for non-accelerator nodes and applies the label precedence of spec §4.9:
    - explicit family label, then product label mapped through the family table, then `Unknown (<vendor>)`;
    - family names are display-cased: `Hopper`, `Blackwell`, `Ampere`, `Ada Lovelace`, `Turing`, `Volta`, `CDNA`;
    - `Count` is the physical GPU count: the capacity of the vendor's main resource, or the `nvidia.com/gpu.count` label for MIG nodes.
  - `resources.FamilyForProduct(product string) string` does a case-insensitive substring match against the family table.
  - Node builtin columns become `Status, Roles, Version, Accelerator, GPUs`:
    - `Accelerator` is `<short product> · <family>`, e.g. `H100 80GB · Hopper`, `L40S · Ada Lovelace`, `B200 · Blackwell`, or empty;
    - `GPUs` is `allocatable/capacity`, e.g. `8/8`, typed `string`; empty for non-accelerator nodes.
    - This replaces Task 7's `GPUs` column.
  - Pod builtin columns become `Ready, Status, Restarts, GPUs, Node`. `GPUs` is the sum of accelerator requests over containers, or the max over init containers if that's larger (the scheduler's rule); empty when 0.
  - `stream.Row` gains `Accelerator *resources.Accelerator` (`json:"accelerator,omitempty"`), set by `BuildRow` for Node rows only.
  - `core.API` gains:
    - `NodeResources(ctx, ref stream.ObjectRef) (ResourceSummary, error)`
    - `ClusterSummary(ctx, clusterID string) (ClusterSummary, error)`
  - Types:
    - `type ResourceLine struct{ Name string; Capacity, Allocatable, Requested, Limits string; RequestedFraction float64 }`
    - `type ResourceSummary struct{ Lines []ResourceLine; Accelerator *resources.Accelerator }`: lines in order `cpu, memory, ephemeral-storage, pods`, then accelerator resources sorted by name.
    - `type GPUInventoryRow struct{ Vendor, Family, Product string; Nodes, GPUs, Allocatable, Requested, Free, NotReady, Cordoned int64 }`
    - `type ClusterSummary struct{ Totals []ResourceLine; GPUs []GPUInventoryRow }`
  - `Requested` and `Limits` are sums over pods with `spec.nodeName == node` whose phase isn't Succeeded or Failed. Pods are listed with a field selector, not from an informer. Quantities are formatted with `resource.Quantity.String()`.

- [ ] **Step 1: Write failing tests:**
  - `TestNodeAcceleratorGFDFamilyLabelWins`: B200 fixture, family label `blackwell` → `Blackwell`.
  - `TestNodeAcceleratorProductMapsFamily`: H100 → `Hopper`; L40S → `Ada Lovelace`.
  - `TestNodeAcceleratorMIGMixed`: no `nvidia.com/gpu`, has `nvidia.com/mig-1g.10gb: 56` and label `nvidia.com/gpu.count: 8` → `MIG=true`, `Count=8`.
  - `TestNodeAcceleratorAMD`: MI300 → `CDNA`, vendor `amd`.
  - `TestNodeAcceleratorVendorOnly`: → `Unknown (nvidia)`.
  - `TestNodeAcceleratorNoneIsNil`
  - `TestNodeColumnsAcceleratorAndGPUs`: `H100 80GB · Hopper`, `8/8`.
  - `TestPodGPUsColumnSumsRequests`: 2 containers requesting 2 and 1 → `3`; init container requesting 4 → `4`.
  - `TestBuildRowCarriesAcceleratorForNodesOnly`
  - `TestNodeResourcesIncludesGPUAfterEphemeralStorage`: line order, requested from 2 running pods, a Succeeded pod ignored.
  - `TestClusterSummaryGPUInventoryByFamily`: 2 H100 nodes (one cordoned) and 1 L40S node → 2 rows, with `Cordoned=1` counted separately.
- [ ] **Step 2: Run** `go test ./internal/resources/ ./internal/stream/ ./internal/core/` → FAIL.
- [ ] **Step 3: Implement.** Keep the vendor/resource table and the family table as package-level data in `accelerator.go`.
- [ ] **Step 4: Run** `go test -race ./internal/...`, `make lint` → PASS.
- [ ] **Step 5: Commit** `feat(resources): GPU-first accelerator model, node/pod GPU columns and resource summaries`

---

### Task 25: GPU-first UI — accelerator icon, resources card, cluster overview

Runs after Task 20. Spec §6.1.

**Files:**
- Create: `web/src/features/gpu/AcceleratorIcon.tsx`, `web/src/features/gpu/familyTokens.ts`, `web/src/features/gpu/GpuFilterChips.tsx`, `web/src/features/details/ResourcesCard.tsx`, `web/src/features/overview/ClusterOverview.tsx`
- Modify: `web/src/features/resources/ResourceTable.tsx` (icon in the Name cell for node rows), `web/src/features/resources/ResourceSidebar.tsx` (Overview entry first), `web/src/features/details/DetailPanel.tsx` (Resources section for nodes and pods), `web/src/transport/types.ts` (`Accelerator`, `ResourceSummary`, `ClusterSummary`)
- Test: `web/src/features/gpu/AcceleratorIcon.test.tsx`, `web/src/features/gpu/GpuFilterChips.test.tsx`, `web/src/features/details/ResourcesCard.test.tsx`, `web/src/features/overview/ClusterOverview.test.tsx`

**Interfaces:**
- Consumes: `Row.accelerator`; `NodeResources`; `ClusterSummary` (Task 24).
- Produces:
  - `AcceleratorIcon({ accelerator, size })`: an inline SVG chip glyph drawn for Spar (no vendor logos).
    - Vendor tint comes from `familyTokens.ts`, with light and dark tokens that pass AA contrast.
    - A short family badge: `Hopper`, `Blackwell`, `Ampere`, `Ada`, `Turing`, `Volta`, `CDNA`, `TPU`, `Neuron`, `Gaudi`, or `?` for unknown.
    - `aria-label` is `"<product> (<family>) accelerator"`. A MIG node gets a small `MIG` corner mark.
  - Node rows render the icon before the name. The Accelerator and GPUs columns are visible by default for nodes.
  - `GpuFilterChips`: *All nodes · GPU nodes · one chip per family present*. It filters client-side on `row.accelerator`, and its state lives in the pane.
  - `ResourcesCard({ summary })`: a table with columns Resource, Capacity, Allocatable, Requested, Limits, and a usage bar from `requestedFraction`. GPU rows are labelled `GPU (nvidia.com/gpu)`, with MIG profiles shown individually. Pods show per-container requests and limits, including GPUs.
  - `ClusterOverview({ cluster })`: totals tiles for CPU, Memory, Ephemeral storage and GPUs, plus a GPU inventory table by family and product with nodes, GPUs, allocatable, requested and free. NotReady and cordoned counts are shown as warning pills. It refreshes on demand and every 30s while visible.
  - The cluster rail tooltip shows the GPU total per family for that cluster (from the last `ClusterSummary`).

- [ ] **Step 1: Write failing tests:**
  - `AcceleratorIcon renders family badge and aria-label` (H100/Hopper, L40S/Ada, B200/Blackwell, unknown).
  - `GpuFilterChips shows one chip per family and filters rows`.
  - `ResourcesCard lists GPU after ephemeral storage and shows MIG profiles`.
  - `ClusterOverview shows GPU inventory with cordoned and NotReady counts`.
- [ ] **Step 2: Run** `npm --prefix web test` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check with `make dev` against prod-01: the L40S node pool shows the icon, `L40S · Ada Lovelace` and `4/4`. The node detail Resources card lists GPU, and the overview inventory matches `kubectl get nodes -L nvidia.com/gpu.product`.
- [ ] **Step 5: Commit** `feat(ui): GPU-first node display, resources card and cluster overview`

---

### Task 26: Multiple live contexts — split panes, compare mode, cross-cluster diff

Runs after Task 22. Spec §4.10, §6.2.

**Files:**
- Create: `web/src/features/workspace/SplitWorkspace.tsx`, `web/src/features/workspace/PaneHeader.tsx`, `web/src/features/compare/CompareDialog.tsx`, `web/src/features/compare/useCompare.ts`, `web/src/features/compare/ObjectDiff.tsx`, `web/src/features/compare/normalize.ts`
- Modify: `web/src/state/panes.ts` (split, close, focus, link), `web/src/features/clusters/ClusterRail.tsx` (live set, ⌘-click), `web/src/features/palette/commands.ts` (Split, Compare, Compare with…), `web/src/features/keyboard/useKeymap.ts` (⌘\, ⌘1–⌘4, ⌘W), `web/src/state/workspace.ts`
- Test: `web/src/state/panes.test.ts`, `web/src/features/compare/normalize.test.ts`, `web/src/features/compare/useCompare.test.ts`, `web/src/features/workspace/SplitWorkspace.test.tsx`

**Interfaces:**
- Consumes: the `Subscribe` multi-cluster Query, which returns `invalid` when columns differ (Task 16); `Get`; `ClusterSummary` (Task 24).
- Produces:
  - `panes.ts`:
    - `split(paneId, dir: 'h'|'v')`, capped at 4 panes; a 5th split is a no-op that returns `false`;
    - `close(paneId)`, which keeps at least 1 pane;
    - `focus(paneId)`;
    - `linkFilters(groupId, paneIds)`: linked panes share `gvr`, `namespaces` and `search`.
  - Live set: `liveClusters: string[]` in the workspace store. ⌘-click in the rail toggles membership, and opening a pane on a cluster adds it. A cluster leaves the live set only when the user removes it, after which its pane subscriptions are released.
  - `SplitWorkspace`: resizable panes with min width 360px. Each pane has a `PaneHeader` showing the cluster name, health dot and production accent, and its own guards (read-only and production apply per pane).
  - `useCompare({ gvr, clusters })`:
    - first tries one multi-cluster `Subscribe` and returns `{ mode: 'merged', state }`;
    - on `invalid` from column mismatch, returns `{ mode: 'side-by-side', paneIds }` after creating linked panes, one per cluster.
  - `normalize.ts`: `normalizeForDiff(obj): string`. It removes `status`, `metadata.managedFields`, `resourceVersion`, `uid`, `creationTimestamp`, `generation`, `selfLink` and the last-applied annotation, sorts map keys, and emits YAML.
  - `ObjectDiff({ left: ObjectRef, right: ObjectRef })`: a Monaco diff of the two normalised YAMLs. The title shows `cluster/namespace/name` on each side.
    - Compare with… defaults to the same namespace and name in the other cluster, with a picker if it isn't found.
    - Secrets are compared using masked values only, never revealed.

- [ ] **Step 1: Write failing tests:**
  - `panes split caps at 4 and close keeps one`
  - `linked panes share gvr namespaces and search`
  - `useCompare falls back to side-by-side on invalid`
  - `normalizeForDiff strips volatile fields and sorts keys`
  - `SplitWorkspace renders independent clusters per pane with production accent`
- [ ] **Step 2: Run** `npm --prefix web test` → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Manual check: make prod-01, ss-inw03 and the EKS UAT clusters live. Split into 3 panes on Nodes, compare Deployments merged, and diff a same-named Deployment across two clusters.
- [ ] **Step 5: Commit** `feat(ui): multiple live contexts with split panes, compare mode and cross-cluster diff`

---

### Task 27: Cold-sync performance on real clusters (backend)

Runs after Task 20. On prod-01, the first load of about 5.7k pods took 25–60s, while envtest loads 10k pods cold in 539ms. Find the cause and fix it.

**Files:**
- Create: `internal/cache/timing.go` (debug timings)
- Create: `test/live/coldsync_test.go` (`//go:build live`; reads `SPAR_LIVE_CONTEXT` and is skipped when that's unset)
- Modify: whatever the measurements show is responsible (expected: `internal/cache`, `internal/cluster`, `internal/core`)

**Interfaces:**
- `core.API.Debug` gains `Timings []SyncTiming{Cluster, GVR, Scope string; SSAR, FirstList, Synced, Objects int64 /*ms, count*/; Pages int; WatchList bool}`, one per informer start, keeping the last 50.
- The cold load is broken into stages, each measured: SSAR scope checks, reflector LIST (pages and bytes), whether WatchList streaming was used, the transform, the store, and row building in the hub.

- [ ] **Step 1: Measure.** Run `go test -tags live -run ColdSync ./test/live/` against `SPAR_LIVE_CONTEXT=<prod-01 context>`. It logs the timing for each stage for pods, replicasets and nodes (read-only). Record the numbers in the report.
- [ ] **Step 2: Fix the dominant stage.** Candidates, pick based on the evidence:
  - Set the reflector's list page size (`WatchListPageSize`).
  - Enable WatchList where the server supports it, and verify it's actually used.
  - Cache SSAR scope results per (cluster, GVR) for 60s.
  - Set the REST client's QPS/Burst (the client-go default of 5/10 throttles discovery and SSAR).
  - Request protobuf content type for built-in types.
- [ ] **Step 3: Regression test.** Add an envtest test for the specific fix, for example asserting a QPS above 5 or that the SSAR cache is hit on re-subscribe.
- [ ] **Step 4: Re-measure.** Re-run Step 1. Target: a cold Pods load on prod-01 under 10s, or a documented network-bound floor with evidence. Record before and after.
- [ ] **Step 5: Commit.** Message: `perf(cache): <the specific fix> — cold pods sync <before>s → <after>s on a 5.7k-pod cluster`.

---

### Task 28: Cluster catalog tree and hotbar (spec §6.3)

Runs after Task 27.

**Files:**
- Create: `internal/cluster/provider.go`, `internal/cluster/provider_test.go`
- Create: `web/src/features/catalog/ClusterTree.tsx`, `ClusterAvatar.tsx`, `Hotbar.tsx`, `providerGlyphs.tsx`, `color.ts`
- Modify: `internal/cluster/manager.go` (`Info.Provider`, `Info.Source`), `internal/config/config.go` (`Hotbar []string`, `ClusterTags.Color string`), `web/src/features/clusters/clusterStore.ts`, `web/src/app/AppShell.tsx` (replace ClusterRail with ClusterTree; keep ClusterRail tests green or migrate them)

**Interfaces:**
- `cluster.DetectProvider(server, contextName string) string` returns `eks|gke|aks|generic`.
- `Info.Provider` is that string. `Info.Source` is the kubeconfig file or folder it came from.
- `config.Config.Hotbar []string` and `ClusterTags.Color string` round-trip through Save/Load.
- `color.ts`: `clusterColor(id) → oklch string`. It's stable for a given ID and passes AA contrast in both themes. A colour override wins when set.
- `ClusterTree`:
  - groups by `Source` under "Local kubeconfigs";
  - shows a disabled "Cloud accounts (Phase 2)" group;
  - has a search filter;
  - middle-truncates long ARNs and shows the full name in a tooltip;
  - expanding a cluster makes it live and renders a slot for Task 29's navigation tree.
- `Hotbar`: drag to reorder, ⌘⇧1–⌘⇧9 to jump, and changes persist through `SetHotbar(ids)`. Add `core.API.SetHotbar` and bind it in Wails.

- [ ] **Step 1: Write failing tests.**
  - Go: `TestDetectProvider` (EKS ARN, `*.eks.amazonaws.com`, `gke_` prefix, `*.azmk8s.io`, RKE2 → generic); `TestHotbarRoundTrip`.
  - Web: `ClusterTree groups by source and filters`, `clusterColor is stable and distinct`, `Hotbar reorder persists via SetHotbar`, `long ARN is middle-truncated with full title`.
- [ ] **Step 2: Run** the Go and web tests → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Check with `make dev`: your 26 contexts are grouped, EKS/GKE/AKS glyphs show, and the hotbar works.
- [ ] **Step 5: Commit.** Message: `feat(ui): cluster catalog tree with provider detection, stable colours and hotbar`.

---

### Task 29: Per-cluster navigation tree (spec §6.4, Phase 1 entries)

Runs after Task 28. It replaces the flat ResourceSidebar.

**Files:**
- Create: `web/src/features/nav/NavTree.tsx`, `navModel.ts`, `ApplicationsView.tsx`
- Modify: `web/src/features/resources/ResourceSidebar.tsx` (fold into NavTree or delete, and migrate its tests), `internal/resources/registry.go` (category for `resource.k8s.io` → `Device Resources`, Gateway API → Network)

**Interfaces:**
- `navModel.ts`: `buildNav(types: ResourceType[]): NavNode[]`. It's pure.
  - It follows the fixed order of spec §6.4, Phase 1 entries only.
  - An entry is included only if its GVR, or any GVR in its group, is in discovery.
  - Custom Resources are grouped by API group, then kind.
  - Device Resources contains the DRA kinds that are present.
- `NavTree`: expand state is per cluster in the workspace store, and selecting an entry opens it in the focused pane.
- `ApplicationsView`:
  - groups Deployments, StatefulSets and DaemonSets (from subscriptions) by `app.kubernetes.io/part-of` → `app.kubernetes.io/name` → `app`;
  - rolls health up to ok/warn/error;
  - clicking a workload opens it.

- [ ] **Step 1: Write failing tests:**
  - `buildNav hides absent APIs and keeps spec order`
  - `Device Resources appears only with resource.k8s.io kinds`
  - `Custom Resources grouped by API group`
  - `ApplicationsView groups by part-of then name and rolls up health`
  - Go: `TestCategoryDRAAndGatewayAPI`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Check with `make dev` on prod-01.
- [ ] **Step 5: Commit.** Message: `feat(ui): per-cluster navigation tree with discovery-driven entries, Applications and Device Resources`.

---

### Task 30: Pod table — container circles, QoS, links, metrics-server usage (spec §6.5)

Runs after Task 29.

**Files:**
- Modify: `internal/stream/query.go` (`Row.Containers`, `Row.Owner`), `internal/resources/columns_builtin.go` (Pod columns per §6.5), `internal/resources/status.go`
- Create: `internal/core/metrics.go`, `internal/core/metrics_test.go`
- Create: `web/src/features/resources/cells/ContainerDots.tsx`, `LinkCell.tsx`, `WarningCell.tsx`, `web/src/features/resources/usePodMetrics.ts`
- Modify: `web/src/features/resources/ResourceTable.tsx`, `web/src/transport/types.ts`

**Interfaces:**
- `type ContainerState struct{ Name string; Init bool; State string /*running|waiting|terminated*/; Ready bool; Reason string; ExitCode int32; Restarts int32 }`, with JSON lowerCamel.
- `Row.Containers []ContainerState` is set for pods only: init containers first, in spec order.
- `Row.Owner *OwnerLink{Kind, Name string}` is the controller ownerRef.
- `Row.Warning string` is non-empty for a failing condition or a known bad state such as CrashLoopBackOff or ImagePullBackOff.
- Pod builtin columns: `Ready, Status, Restarts, GPUs, Node, QoS, Controlled By`. The Containers, CPU and Memory cells are rendered on the client from structured fields.
- `core.API.PodMetrics(ctx, cluster string, namespaces []string) (map[string]Usage, error)`, where `Usage{CPU, Memory string}` and the key is `namespace/name`.
  - It reads `metrics.k8s.io/v1beta1` PodMetrics and sums the containers.
  - If the API is missing it returns `not_found` with the message "metrics-server is not installed".
- `usePodMetrics(paneId)` polls every 30s while the Pods table is visible.
- `ContainerDots`: one circle per container with the colour rules from §6.5. Init containers are separated by a thin divider, and each circle has a tooltip.
- Link cells for Namespace, Controlled By and Node open the target in the same pane and push back history.

- [ ] **Step 1: Write failing tests:**
  - Go: `TestRowContainersInitFirstWithStates`, `TestPodWarningCrashLoop`, `TestQoSColumn`, `TestControlledByOwner`, `TestPodMetricsSumsContainers`, `TestPodMetricsMissingAPIIsNotFound`.
  - Web: `ContainerDots colours and order`, `LinkCell navigates`, `metrics columns empty with notice when not_found`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** `go test -race ./internal/...` and the web tests → PASS. Check with `make dev` on prod-01 Pods.
- [ ] **Step 5: Commit.** Message: `feat: pod table with container status circles, QoS, owner/node links and metrics-server usage`.

---

### Task 31: Rich Pod detail renderer (spec §6.6)

Runs after Task 30.

**Files:**
- Create: `web/src/features/details/overviews/PodOverview.tsx`, `PropertiesTable.tsx`, `Collapsible.tsx`, `VolumesSection.tsx`, `ContainerSection.tsx`, `ProbeChips.tsx`, `DetailActions.tsx`, `overviews/registry.ts`
- Modify: `web/src/features/details/DetailPanel.tsx` (kind-specific Overview via the registry, with a generic fallback)

**Interfaces:**
- `overviews/registry.ts`: `overviewFor(kind) → Component | null`, with Pod registered.
- `PodOverview({ obj, ref, events })` renders the sections of spec §6.6 in order: Properties, Pod Volumes, Init Containers, Containers, Events.
  - Times are shown as relative plus absolute, in the local timezone.
  - `valueFrom` env vars show only the reference.
  - Port **Forward…** buttons are disabled with the tooltip "Port-forward arrives in Phase 2".
  - The metrics slot shows current usage from `PodMetrics` and keeps a placeholder for Phase 3 charts.
- `DetailActions`: Logs, Shell, Edit, Delete, Copy name, Copy kubectl. It respects the read-only and production guards from Task 20.

- [ ] **Step 1: Write failing tests:**
  - `PodOverview renders properties, volumes grouped by type, init and main containers`
  - `env valueFrom secretKeyRef shows reference only`
  - `probe chips show handler and thresholds`
  - `Forward disabled with phase tooltip`
  - `actions disabled on read-only`
  - Use a fixture modelled on a real Istio-injected pod: istio-init plus main plus istio-proxy, with probes, ports and 6 volume types.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Check with `make dev` on a prod-01 pod.
- [ ] **Step 5: Commit.** Message: `feat(ui): rich pod detail with properties, volumes, containers, probes and actions`.

---

### Task 32: Resizable columns, detail panel and dock (spec §6.7)

Runs after Task 21, the dock.

**Files:**
- Create: `web/src/features/layout/Splitter.tsx`, `web/src/features/layout/useResizable.ts`
- Modify: `ResourceTable.tsx` (column resize with TanStack column sizing; double-click to auto-fit), `state/panes.ts` (`columnWidths: Record<string, number>` per gvr), `AppShell.tsx` / `Workspace.tsx` (detail and dock splitters), `features/dock/dockStore.ts` (height)

**Interfaces:**
- `Splitter({ orientation, min, max, value, onChange, onCollapse })` supports keyboard (arrow keys move 16px, Enter toggles collapse) and has `role="separator"` with the aria values set.
- Sizes persist through the workspace store (Task 22 saves them).

- [ ] **Step 1: Write failing tests:**
  - `column resize updates pane columnWidths`
  - `double-click auto-fits`
  - `detail splitter clamps to min/max and collapses`
  - `dock height persists`
  - `splitter is keyboard accessible`
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit.** Message: `feat(ui): resizable columns, detail panel and dock`.

---

### Task 33: Settings and in-app config editing (spec §6.7)

Runs after Task 22, which adds themes, the palette and persistence.

**Files:**
- Create: `internal/core/settings.go`, `internal/core/settings_test.go`, `internal/cluster/kubeconfig_edit.go`, `internal/cluster/kubeconfig_edit_test.go`
- Create: `web/src/features/settings/SettingsDialog.tsx`, `KubeconfigEditor.tsx`
- Modify: `internal/core/api.go`, `internal/transport/wails/app.go`, `web/src/features/palette/commands.ts` (Open Settings, ⌘,)

**Interfaces:**
- `core.API` gains:
  - `GetSettings() (Settings, error)` and `SaveSettings(Settings) error`.
    - `Settings{KubeconfigSources []string; Clusters map[string]ClusterTags; Hotbar []string; Theme string; InformerGraceSeconds, LogBufferLines, MetricsPollSeconds int}`.
    - Saving validates, applies live (reloading sources and restarting nothing else) and writes atomically.
  - `ListKubeconfigFiles() ([]string, error)`: only files under the configured sources.
  - `ReadKubeconfig(path) (string, error)` and `WriteKubeconfig(path, content string) error`.
    - The path must be under a configured source, or the call returns `forbidden`.
    - Content is validated with `clientcmd.Load`; invalid content returns `invalid` with the parse error.
    - The previous file is written to `<path>.bak` with mode 0600, then the new one is written atomically with mode 0600.
    - Each write gets an audit entry with verb `kubeconfig-write`.
  - `RenameContext(path, old, new)`, `DeleteContext(path, name)` and `SetContextNamespace(path, name, ns)` go through the same write path.
- `SettingsDialog` has tabs: General (theme and intervals), Kubeconfig sources, Clusters (tags and colour), Hotbar, Kubeconfig files (opens `KubeconfigEditor` with the Monaco Editor from `lib/monaco`).

- [ ] **Step 1: Write failing tests:**
  - Go: `TestWriteKubeconfigRejectsOutsideSources`, `TestWriteKubeconfigRejectsInvalid`, `TestWriteKubeconfigKeepsBak0600`, `TestRenameDeleteContext`, `TestSaveSettingsAppliesSourcesLive`, `TestKubeconfigWriteAudited`.
  - Web: `SettingsDialog saves and applies theme`, `KubeconfigEditor shows invalid error and keeps text`.
- [ ] **Step 2: Run** → FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run** → PASS. Check with `make dev`: edit a temp kubeconfig source, and confirm the watcher reloads the cluster list.
- [ ] **Step 5: Commit.** Message: `feat: in-app settings and safe kubeconfig editing with validation, backup and audit`.

---

## Spec coverage map

| Spec | Task(s) |
|---|---|
| §3.1 one `core.API`, transport adapters, no listener | 16, 18 |
| §3.3 layout | All (File Structure) |
| §3.4 API + push events | 1 (event), 11, 16, 18 |
| §4.1 subscriptions, scope, refcount, grace | 8, 9, 11 |
| §4.2 rows vs objects | 10, 11 |
| §4.3 150ms batching, queue limit, resync | 10, 11 |
| §4.4 strip transform, secrets metadata-only | 8, 16 |
| §4.4 WatchList streaming | 16 (`Bootstrap` sets `KUBE_FEATURE_WatchListClient=true` in the process environment before creating any client, unless the user already set it), 17 (perf run logs whether the server streamed the initial list) |
| §4.5 writes, 409 three-way, no optimistic UI | 16, 17, 20 |
| §4.6 discovery cache + CRD refresh, columns | 6, 7, 16, 17 |
| §4.7 kubeconfig sources/watch, exec auth, health states | 3, 4, 5 |
| §4.8 cross-cluster queries | 11 (backend). UI multi-cluster selection is Phase 6 per §11 |
| §5.1 single-pod logs | 14, 21 |
| §5.2 shell | 15, 21 |
| §5.5 Phase 1 edit/delete | 16, 20 |
| §5.7 production, readOnly, audit | 2, 12, 16, 20 |
| §6 UI/UX | 18–22 |
| §9 error table | 1, 4, 11, 14, 16, 20 |
| §10 testing | Every task, plus 17 and 23 |
| §4.9 accelerators (GPU-first) | 24 (backend), 25 (UI) |
| §4.10 / §6.2 multiple live contexts, compare, cross-cluster diff | 16 (multi-cluster header check), 19 (pane model), 26 |
| §6.1 GPU-first presentation | 25 |
| §6.3 cluster catalog, hotbar | 28 |
| §6.4 navigation tree, Applications, Device Resources | 29 |
| §6.5 Pod table (circles, QoS, links, metrics-server) | 30 |
| §6.6 Pod detail | 31 |
| §6.7 resizing, themes, settings, kubeconfig editing | 32, 22 (themes), 33 |
| Cold-sync performance on real clusters | 27 |
| §6.8 GitOps, §6.9 Security Center, cloud discovery | Phase 2 plan |
| §11.1 acceptance criteria | 23 Step 5 |
