# Spar Phase 1 build log

- Branch: `feat/phase-1-core` (GitHub: https://github.com/SeptBlast/spar/tree/feat/phase-1-core)
- Plan: `docs/superpowers/plans/2026-10-20-phase-1-core-desktop.md`
- Last updated: 2026-12-06 (Task 23 done; PRs #1-#5 merged)

Each task in the plan goes to one builder agent, which writes the tests first and then the code. When the builder finishes, an independent reviewer checks the commit range against the spec and for code quality. If the reviewer finds a Critical or Important problem, the builder gets a fix round and a second review follows. Minor findings are written into the ledger as deferred, and some are carried into a later task's brief. Only one agent writes to git at a time, so a fix round is held until the other agent's task has committed. The branch is pushed to origin after each completed task.

Progress: all 33 plan tasks and 28b are done. PRs #1 (up to Task 21), #2 (Task 32), #3 (Task 22), #4 (Task 33, logo) and #5 (Task 26) are merged into `main`; Task 23 is on `feat/phase-1-e2e`. Remaining: the final whole-branch review and the Phase 1 acceptance walkthrough. Task 21 still needs its independent review and live check. Draft PR: https://github.com/SeptBlast/spar/pull/1

> **RESUMED 2026-12-05.** Development was paused on 2026-10-21 at 11:23 IST and resumed on 2026-12-05 in a new session.
>
> - The original Task 21 implementer agent could not be resumed, so the main agent finished Task 21 from `task-21-report.md` and committed `e7bc50e` (`feat(ui): dock with log viewer and terminal`). 273 web tests pass, the web build succeeds, `make lint` reports 0 issues and `go test ./internal/...` passes.
> - **Task 21 still needs:** the independent review (no reviewer agent was available in that session), the live check (follow a busy pod's logs; open a shell, run `top`, resize the window), and a manual check that the Blob download works in the Wails WKWebView.
> - **What remains of Phase 1:** Task 32 (resizable columns, detail panel, dock), Task 22 (command palette, keyboard, persistence, theme, debug panel), Task 33 (settings and in-app kubeconfig editing), Task 26 (multiple live contexts), Task 23 (kind e2e, Playwright smoke, CI, developer docs), then the final whole-branch review. Remaining: the final review and the acceptance walkthrough.
> - **Draft PR:** https://github.com/SeptBlast/spar/pull/1 (`feat/phase-1-core` into `main`). Merge only after the final review and the owner's approval.
> - **Preview app:** `~/Applications/Spar Preview.app`, built from the detached worktree `~/open-source-project/spar-preview` at origin `feat/phase-1-core`. Refresh with `.superpowers/refresh-preview.sh`.

## 1. Status

| # | Title | Status | Commits | Review outcome |
|---|---|---|---|---|
| 1 | Repository scaffold and error model | done | 6264c5a | clean |
| 2 | Config (`~/.spar/config.yaml`) | done | f73084f | clean |
| 3 | Kubeconfig sources and context loading | done | 385d323 | clean |
| 4 | Connection manager and health | done | 9b88a98, fix 6d036f0 | 1 fix round (1 Critical, 1 Important) |
| 5 | Kubeconfig file watching | done | 13e3754, fix d954c70 | 1 fix round (2 Important) |
| 6 | Discovery registry | done | 81b2be7 | clean |
| 7 | Columns and status | done | c270ba6, fix ea44ce0 | 1 fix round (1 Important) |
| 8 | Informer cache manager | done | 018810a | clean |
| 9 | Scope selection (SelfSubjectAccessReview) | done | e359e3f | clean |
| 10 | Stream query, filter and coalescer | done | 32aef9b | clean |
| 11 | Subscription hub | done | d6ba26e, b4d5e55 | 1 fix round (sleep-based negative test assertions replaced with flush synchronisation) |
| 12 | Audit log | done | a245e4b | clean |
| 13 | Session registry | done | 78dc338 | clean |
| 14 | Log streaming | done | e69b35e, 58f7448 | 1 fix round (long-line cut could split a UTF-8 character) |
| 15 | Exec | done | 6b3ca60, 1747176 | 1 fix round (bash→sh retry lost first keystroke and resizes; exit codes; 404 retry) |
| 16 | Core API | done | 6a458a8, ebf3bf2 | 1 fix round (secret leak via last-applied annotation; blind overwrite; exec on read-only; tag data race) |
| 17 | envtest integration suite and perf benchmark | done | 60c80ed, fd6f67a | 1 fix round (perf query scoped to its namespaces; env and namespace cleanup). 10k pods: warm snapshot 28-36ms, 90-98 MiB heap |
| 18 | Desktop shell: Wails adapter, transport, scaffold, cluster rail | done | 4966052, 356bdec | 1 fix round (panic recovery at Wails boundary; removed contexts pruned; CSP; ObjectRef JSON tags) |
| 19 | Resource sidebar, filters, virtualised live table, pane model | done | 84a5e0e, 80c84c2 | 1 fix round (syncing state; filters respect external pane writes; per-type table reset). Live: 5.7k pods on prod-01, ~32 DOM rows |
| 20 | Detail panel, YAML editor with conflict handling, guarded delete | done | 2abb706 | clean (approved; minors carried to Task 31) |
| 21 | Bottom dock: logs and terminal | done | e7bc50e | reviewed (post-merge, `fix/phase-1-reviews`): 2 Important fixed, minors deferred |
| 22 | Command palette, keyboard, persistence, theme, debug panel | done | PR #3 (merged) | reviewed (post-merge): 3 Important fixed, minors deferred |
| 23 | kind e2e, Playwright smoke, CI, developer docs | done | PR #6 (merged) | reviewed (post-merge): 2 Important fixed, 1 descoped by owner, minors deferred |
| 24 | Accelerator model, GPU columns, resource summaries (backend) | done | daa1c69, b5a2621, 97e9524 | 2 fix rounds (MIG units; untrusted family labels; paged pod list; whole-token product matching; scheduler sidecar rule) |
| 25 | GPU-first UI (icon, resources card, cluster overview) | done | 82a905f, 0fc5849 | 1 fix round (pod totals single-sourced in backend PodResources incl. sidecars, overhead and unbounded limits; MIG labelling; stale summary cache) |
| 26 | Multiple live contexts (split panes, compare, cross-cluster diff) | done | PR #5 (merged) | reviewed (post-merge): 4 Important fixed, minors deferred |
| 27 | Cold-sync performance on real clusters | done | a0efbdb | clean. Root cause: WatchList initial sync is uncompressed (48 MB vs 6 MB gzip LIST). prod-01 cold pods 24.6s → 4.3s |
| 28 | Cluster catalog tree and hotbar | done | 2342fdf, 4b046e8 | 1 fix round (Critical: background retry re-ran SSO credential plugins; implicit connects removed; ⌥⌘1–9 hotbar; keyboard-accessible tree) |
| 29 | Per-cluster navigation tree (incl. Applications, Device Resources) | done | 6ff8d0b, 825d04d | 1 fix round (panes follow explicit activations only; incremental Applications grouping; discovery retry) |
| 30 | Pod table: container circles, QoS, links, metrics-server usage | done | f59f572, 4c0ee7b | 1 fix round (waiting state, live not-ready warning, evicted warning, guarded metrics polling) |
| 31 | Rich Pod detail | done | 18d6700, fd77108 | 1 fix round (fixture coverage for sidecars and probes; safe clipboard and quoting; accelerator list sync test) |
| 32 | Resizable columns, detail panel, dock | done | PR #2 (merged) | reviewed (post-merge): 3 Important fixed, minors deferred |
| 33 | Settings and in-app kubeconfig editing | done | PR #4 (merged) | reviewed (post-merge): 3 Important fixed, minors deferred |

Notes:
- Task 6 had no separate failing-test step (recorded as a process minor).
- Task 9's reviewer output was partly garbled by compression. No Critical or Important finding was reported.
- Task 11's hub commit reports 12 tests (7 from the brief, 5 extra), passing under `-race`, and a mutation check where removing the `isInInitialList` skip made a test fail.
- Other commit on the branch: 6fc6a55 `chore: ignore .superpowers scratch directory`.

## 2. Package map

Dependencies are the in-repo imports in non-test files at `ecc529d`.

### Go: `internal/*`

| Package | What it does | Depends on |
|---|---|---|
| `apierr` | Error model: Kubernetes errors map to coded errors (`unreachable`, `forbidden`, `conflict`, `not_found`, `invalid`, `auth_expired`, `internal`) | none |
| `event` | Event types and payloads pushed from the core to the UI. Fields that would reference later packages are typed `any` to avoid import cycles | `apierr` |
| `config` | Loads and saves `~/.spar/config.yaml` (cluster tags, hotbar, settings); `Dir()` creates `~/.spar` at 0700 | `apierr` |
| `cluster` | Loads contexts from kubeconfig files and folders, the connection manager (dial, probe, health states, backoff retry only for clusters that were Ready, `auth_expired` marking), the kubeconfig file watcher, and cloud provider detection (EKS, GKE, AKS, generic) | `apierr`, `config`, `event` |
| `resources` | Discovery registry (categories, CRD marking, sorting), builtin and CRD printer columns, status classification, the accelerator model (vendor/family/product detection, MIG, scheduler request rule), Pod container states, owner links and Pod warnings | `apierr` |
| `cache` | Ref-counted dynamic informers per cluster and resource with idle grace and a strip transform; scope selection (namespace or cluster-wide) via SelfSubjectAccessReview; `Peek` for cache-only object reads; sync timing records; informers sync with gzip LIST and treat WatchList as opt-in | `apierr`, `cluster`, `resources` |
| `stream` | Query matcher and row builder, change coalescer, and the subscription hub (snapshot, batched deltas, resync on overflow, per-cluster drop on 401) | `apierr`, `cache`, `cluster`, `event`, `resources` |
| `audit` | Append-only JSONL audit logger | none |
| `ops` | Session registry with lifecycle events, batched pod log streaming (UTF-8-safe truncation), pod exec with websocket/SPDY fallback, bash to sh retry and resize | `apierr`, `event` |
| `core` | The `core.API` facade, the only contract with the UI (23 methods). Enforces read-only, production and audit guards, Secret masking, optimistic-concurrency Apply, and the no-implicit-contact rule. Also `Bootstrap`, node/cluster/pod resource summaries, pod metrics, `Debug` | `apierr`, `audit`, `cache`, `cluster`, `config`, `event`, `ops`, `resources`, `stream` |
| `transport/wails` | Wails adapter: one bound method per `core.API` method (parity test), panic recovery at the boundary, errors as JSON, events through `runtime.EventsEmit` | `apierr`, `cluster`, `config`, `core`, `event`, `ops`, `resources`, `stream` |

### Entry point and tests

| Path | What it does |
|---|---|
| `cmd/spar` | Wails v2 desktop entry point. Embeds `web/dist`, calls the bootstrap, bundle id `dev.spar.Spar` |
| `test/envtest` | Integration suite against a real kube-apiserver (envtest, Kubernetes 1.37): lifecycle, RBAC, conflict, auth expiry (simulated 401), cold-sync compression tests, and the 10k-pod perf benchmark (`make perf`) |
| `test/live` | Read-only measurements against a real cluster, behind the `live` build tag (`SPAR_LIVE_CONTEXT=<context> go test -tags live ...`). Holds the Task 27 cold-sync and wire-format tests |

### UI: `web/src/features/*`

| Feature | What it does | Task |
|---|---|---|
| `actions` | Guard hooks (`useClusterGuards`), `GuardedButton` and the production-confirm `ConfirmDeleteDialog` | 20 |
| `catalog` | Cluster tree grouped by kubeconfig source, provider glyphs, stable per-cluster colours, hotbar, keyboard model (⌥⌘1-9) | 28 |
| `clusters` | Cluster store (live clusters, focus, activation intent), health dots, `useClusterUsable` gate | 18, 28 |
| `details` | Detail panel (Overview, YAML, Events tabs), node/pod `ResourcesCard`, `usePodResources`, `useNodeResources`, and the Pod overview registry (`overviews/`: properties, volumes, containers, probe chips, detail actions) | 20, 25, 31 |
| `dock` | Bottom dock: `Dock` (tab strip, resize handle, ⌘J toggle, ⌘W close), `dockStore` (sessions, ring buffers, exec backlog, orphan events, serialize/hydrate for Task 22), `podTarget` (containers with init/sidecar kinds) | 21 |
| `editor` | Monaco YAML editor, conflict dialog, editor theme | 20 |
| `gpu` | `AcceleratorIcon`, `familyTokens` (vendor tints and contrast-checked colours), `GpuFilterChips` and `gpuFilter` (`pane.gpuFilter`) | 25 |
| `debug` | `DebugPanel` (⌘⇧D): polls `Debug()` every 2 s | 22 |
| `keyboard` | `useKeymap` (⌘K, ⌘⇧D, j/k, Enter, Esc, /, e, l, s, Ctrl+D) and `keyActions` shared with the palette | 22 |
| `layout` | `Splitter`: role="separator" drag handle with arrow keys (16px), Home/End, Enter to collapse; used by table columns, the detail panel and the dock | 32 |
| `palette` | `CommandPalette` (cmdk, ⌘K) over `buildCommands`: clusters, resource types, object jump, selection actions (mutations disabled on read-only), view and theme commands with shortcuts | 22 |
| `settings` | `SettingsDialog` (⌘,): General, Kubeconfig sources, Clusters, Hotbar, Kubeconfig files; `KubeconfigEditor`; `useAppSettings` (log buffer, metrics poll) | 33 |
| `theme` | `useTheme` light/dark/system and `useApplyTheme` | 22 |
| `logs` | `LogsPane` (virtualised view, container picker, follow, previous, timestamps, wrap, literal/regex search with highlights, matching-only, download), `RingBuffer` with sequence numbers, `logSearch` | 21 |
| `nav` | Per-cluster navigation tree built from discovery, Applications grouping, discovery cache, follow-the-catalog hook | 29 |
| `overview` | `ClusterOverview` with the GPU inventory, and `summaryCache` for tooltips | 25 |
| `resources` | Filters, the virtualised `ResourceTable`, `useSubscription`, cell renderers (container dots, links, warnings), `usePodMetrics`, `usePolledCall`, object links | 19, 30, 25 |
| `terminal` | `TerminalPane`: lazily loaded xterm.js and fit addon, backlog replay, debounced resize, session-ended notice, light/dark theme | 21 |

Other web folders: `web/src/app` (AppShell, Workspace, context), `web/src/state` (pane model and row state), `web/src/transport` (Wails and in-memory transports, `types.ts`), `web/src/lib` (Monaco loader, quantity/age/time helpers, `accelerators.ts`, collation), `web/src/components/ui` (shadcn/Radix primitives).

Not written yet: command palette and persistence (Task 22), resizing (Task 32), settings (Task 33), split panes and compare (Task 26), `test/e2e` (Task 23), `internal/transport/ws` and `cmd/spar-server` (Phase 5).

## 3. Bugs caught by review

One entry per issue fixed in a review fix round. Critical entries are marked. "Fix commit" is the fix round's commit.

### Tasks 4-7

| Task | Problem | Why it mattered to a user | Fix commit |
|---|---|---|---|
| 4 (**Critical**) | A hanging exec credential plugin was not bounded by the probe timeout. client-go runs the plugin command without a context inside RoundTrip, so the dial and probe could block forever | A cluster whose kubeconfig uses a stuck auth plugin would hang its connect attempt and never reach a failed or retry state. The UI would show it connecting indefinitely | 6d036f0: dial and probe are wrapped in an outer time bound (goroutine plus timer) set by `ProbeTimeout`; added `TestHealthExecPluginHangIsBounded` |
| 4 (Important) | A `Connect` that finished after `Close` stored the connection, set state and emitted events on a closed manager | A cluster could show as connected, with events firing, after the manager was shut down | 6d036f0: `Connect` after `Close` returns an `internal` "manager closed" error and leaves the state Disconnected |
| 5 (Important) | The debounce timer could win the select after the context was cancelled, so `Reload` ran after the watcher was cancelled | Kubeconfig reloads and their events could happen after the watcher was stopped | d954c70: the timer case checks `ctx.Err()` before `Reload`; added `TestWatcherNoReloadAfterCancel` |
| 5 (Important) | The debounce test depended on wall-clock timing and was flaky under load | A flaky test hides real failures and blocks the build | d954c70: debounce is an overridable field (zero means 300ms) and the test uses a wider margin |
| 7 (Important) | A shared `*jsonpath.JSONPath` used for CRD printer columns is not goroutine-safe. Hub handlers on different subscriptions can call it at the same time | Concurrent subscriptions to the same CRD could corrupt or race on column values | ea44ce0: a mutex in the closure around evaluation and formatting; added `TestCRDColumnValueConcurrentSafe` |

Caveat on Task 7: the new test did not trigger a race report against the unfixed code in the implementer's single run, so it is a regression guard and not a proven reproducer.

### Tasks 11-17

| Task | Problem | Why it mattered to a user | Fix commit |
|---|---|---|---|
| 11 (Important) | Hub tests asserted that "nothing happened" after a fixed 30ms sleep, so a broken hub could pass | A regression in coalescing or filtering would go unnoticed | b4d5e55: sleeps replaced by flush synchronisation |
| 14 (Important) | Log-line truncation was byte-based and could cut inside a multi-byte character, producing invalid UTF-8 (U+FFFD) | Long log lines containing non-ASCII text showed replacement characters at the cut | 58f7448: the cut is trimmed back to a rune boundary; two tests (multi-byte at the cut, exactly 1 MiB) |
| 15 (Important) | The bash to sh retry shared the stdin pipe and resize queue with the first attempt's goroutines | The first keystroke typed after a fallback was lost and about half of terminal resizes went to a dead stream | 1747176: per-attempt context, pipe and resize queue; SetInput/SetResize re-pointed; the last size is carried over |
| 15 (folded, ruled) | A shell `exit 1` was reported as an error, and a 404 triggered a pointless sh retry | Leaving a shell with a non-zero exit looked like a failure in the terminal pane | 1747176: non-zero exit is a normal end; 404 does not retry |
| 16 (**Critical**) | `render` masked Secret `data` and `stringData` but left the `kubectl.kubernetes.io/last-applied-configuration` annotation, which holds the full Secret for kubectl-applied objects. It leaked through `Get` and the `Apply` result | A user viewing a Secret without clicking Reveal would still see its values in the annotations | ebf3bf2: the annotation is dropped on masked Secrets (and the annotations map if it becomes empty); tests check `Get` and the `Apply` result do not contain the plaintext |
| 16 (Important) | An empty `resourceVersion` removed the field, giving an unconditional overwrite | A save could silently overwrite someone else's change | ebf3bf2: `Apply` returns `invalid` "resourceVersion is required" before any API call |
| 16 (Important, ruled) | `OpenExec` was allowed on a `readOnly` cluster | A shell can change anything, so the read-only tag did not protect the cluster | ebf3bf2: refused with `forbidden` "cluster is read-only", after the audit defer so the refusal is audited |
| 16 (Important, ruled) | Data race on cluster tags between the core's config writes and the cluster manager's reconnect and reload goroutines | Tags (production, read-only) could be read torn under load, and `-race` would fail | ebf3bf2: `cluster.Manager.SetTags` under the manager lock is the single path; the core no longer keeps its own copy |
| 16 (folded) | `Apply` on a Secret whose values were still the mask `***` would write the mask back; `Events` loaded a full Secret just to read its UID | Saving a masked Secret could destroy its real values; Secret values were loaded for no reason | ebf3bf2: masked values are refused with "secret values are masked; reveal the secret before editing"; Events uses a metadata-only Get |
| 17 (Important) | The perf test required exactly 10000 rows from an all-namespace query, so it passed only when run alone | The benchmark was unreliable in a full suite run | fd6f67a: the perf query is scoped to its own namespaces |
| 17 (folded) | Test hygiene: envtest not stopped on panic, namespaces not cleaned (`-count=2` failed), `require` inside `Eventually`, unpinned `apiextensions-apiserver` | Flaky or non-repeatable integration runs | fd6f67a: deferred stop, `t.Cleanup` namespaces, fixes, bumped to v0.37.1 |

### Tasks 18-20 and 24-25

| Task | Problem | Why it mattered to a user | Fix commit |
|---|---|---|---|
| 18 (Important) | Panics in a bound method escaped the JSON error contract: Wails logged them and the JS promise never settled | A backend panic would freeze whatever UI action had called it | 356bdec: named returns plus `recover`, returning `{"code":"internal",...}` JSON |
| 18 (Important) | A removed kubeconfig context never left the cluster rail (the store only upserted) | Deleted clusters stayed in the UI until restart | 356bdec: on "disconnected" the id is dropped from `liveClusters` and a debounced refresh replaces the list |
| 18 (Important) | No Content-Security-Policy | A compromised or injected script could load remote content in the webview | 356bdec: CSP meta injected at build time (`default-src 'self'` and so on); dev HMR unaffected |
| 18 (folded) | Emitter could fire after shutdown; Monaco imported from several places; snapshot fields not optional; `ObjectRef` had no JSON tags; stock bundle id and favicon | Wire-contract and foundation issues that later tasks depended on | 356bdec: `stopped` flag, Monaco re-export in `lib/monaco.ts`, optional fields, camelCase tags, bundle id `dev.spar.Spar`, Spar glyph |
| 19 (Important) | No loading state: a cold load showed "0 items" for about 25 s on prod-01 | The table looked empty or broken while it was syncing | 80c84c2: `loading` flag and a "Syncing <resource>..." state |
| 19 (Important) | Filters overwrote external pane writes 150 ms later | State restored by a later task, or set by a linked pane, would be reset by the filter box | 80c84c2: the filter pushes only the user's own edits and resyncs on outside changes |
| 19 (folded) | Table state (sort, visibility, selection) leaked across resource types and clusters; the event buffer cap could drop a subscription's own snapshot | Wrong sort or selection after switching type; a missing snapshot on a busy stream | 80c84c2: table keyed by cluster and gvr, `sort` and `hiddenColumns` on `Pane`, oldest-first eviction that never drops the own snapshot |
| 24 (Important) | MIG and whole-GPU nodes of the same product merged in the inventory, mixing slices with physical GPUs | GPU counts on MIG nodes were wrong | b5a2621: `MIG` and `Unit` on the inventory row; column shows e.g. "56/56 MIG" |
| 24 (Important) | An unknown family label was shown verbatim (AMD `AI`, lowercase `pascal`) | Wrong or ugly family names on AMD and GFD-labelled nodes | b5a2621: only known family labels are trusted; otherwise the product table, then title-case |
| 24 (Important) | Cluster-wide pod list was not paginated | One huge response held in memory on 10k-pod clusters | b5a2621: paged list (page size 500), items aggregated and never retained |
| 24 (Important) | Product-to-family matching used substrings, so order mattered (A10 versus A100 and so on) and families were missing (B300, GB300, MI325, MI355, A800, H20, RTX PRO 6000 Blackwell) | Wrong family badges for several current GPUs | b5a2621: whole-token matching with table tests |
| 24 round 2 (Important) | The scheduler rule for init containers was wrong: an init container was not added to the sidecars started before it, and the tests asserted the wrong values (5 and 6) | Pod GPU requests were miscounted for pods with sidecars | 97e9524: rule corrected and tests fixed; AMD family label `AI` with no product maps to CDNA (ruled) |
| 25 (Important) | The scheduler effective-request rule existed twice: in Go (`core.effective`) and as a TypeScript port in `podResources.ts`, and the TS copy had no sidecar test. The rule had already been wrong twice before | The Pod "Resources" card could disagree with the Go-side GPU numbers, showing wrong requests and limits for pods with sidecars, overhead or missing limits | 0fc5849: a single source, `core.API.PodResources`; the TS port was deleted |
| 25 (folded) | MIG corner mark exposed to screen readers; unit labels missing in overview tiles; summary cache outlived disconnect; overview mixed health and GPU counts; the Pod GPUs column added MIG slices and whole GPUs into one number | Misleading accessibility text, stale tooltips after disconnect, and a wrong Pod GPUs number | 0fc5849: `aria-hidden` plus "MIG" in the label, "(slices)" labels, cache dropped on leave/`auth_expired`/disconnect with "(as of HH:MM)", health-only counts once loaded, "1 + 2 MIG" Pod column |

### Tasks 28-31

| Task | Problem | Why it mattered to a user | Fix commit |
|---|---|---|---|
| 28 (**Critical**) | After an Unreachable result the manager retried `Connect` on a timer with backoff, forever, re-running the exec credential plugin each time | A Nebius cluster opened a browser SSO login with no user action; the same would hit any exec or auth-provider cluster | 4b046e8: no automatic retry for contexts using `exec` or `auth-provider`; exec failures classify as `auth_expired`; retry only for clusters that were Ready in this process |
| 28 (Important) | `core.conn()` dialed implicitly in 9 callers | Any API call could connect a cluster and run its credential plugin | 4b046e8: `conn()` only uses `Get` and returns `unreachable` "cluster %q is not connected; connect it first"; `ConnectCluster` is the only dial path |
| 28 (Important) | A failed connect left the cluster focused, and hooks subscribed anyway | A failed cluster kept trying to load data | 4b046e8: subscriptions and cluster-scoped calls are gated on the cluster being live and ready; the pane shows a "Connect <cluster>" placeholder |
| 28 (Important) | The hotbar chord ⌘⇧3/4/5 collided with macOS screenshot shortcuts | Jumping to a pinned cluster could trigger a screenshot | 4b046e8: ⌥⌘1-9, and the listener skips editable targets and open dialogs |
| 28 (Important) | The cluster tree was not keyboard accessible | No keyboard access to the catalog | 4b046e8: `role=tree`, roving tabindex, arrow keys, Home/End; hotbar `role=toolbar` |
| 28b (**Critical**, gap in the 401 handling) | A mid-session 401/403 made reflectors re-list, so client-go re-ran the exec credential plugin with no user action, and nothing moved the cluster from Ready to `auth_expired` | Token expiry mid-session would open SSO prompts repeatedly in the background | 4e0f1ca (initial) and 7665eca: on a 401 the cluster is marked `auth_expired` and its informers stop; the user reconnects explicitly |
| 28b (Important) | Exec errors in client-certificate mode were not recognised (client-go only prefixes "getting credentials:" in token mode) | Cert-mode plugin failures were treated as ordinary errors and retried | 7665eca: also matches `exec: executable` and, for exec-auth contexts, any `exec: ` error |
| 28b (Important) | The stale-connection guard was check-then-act | A late 401 from an old connection could stop the informers of a newer connection after reconnect | 7665eca: `MarkAuthExpired(id, conn, msg)` compares the conn under the lock; the cache stores the conn per entry; the core fixture returns a new `*Conn` per dial |
| 28b (Important) | A CRD watch handle could be kept after the cluster was dropped | A leaked handle after disconnect, and no re-watch after reconnect | 7665eca: a generation check under `typesMu`; the handle is released if the generation changed |
| 28b (minor, folded) | No-relist test windows (1.2 s, 1.5 s) were shorter than the reflector's first backoff | Tests could pass while informers were still running | 7665eca: assert the informer is stopped instead |
| 29 (Important) | The pane followed any `focusedCluster` change, including background connects, and kept a stale gvr | A CRD table open on one cluster carried over to a cluster that does not serve it | 825d04d: panes follow explicit catalog and hotbar activations only; only the focused unlocked pane follows; gvr is reset when the target lacks it |
| 29 (Important) | Applications regrouped everything on every delta (O(n log n) per event over about 1.3k workloads) | Slow, flickering Applications view on busy clusters | 825d04d: incremental grouping with stable group identities, memoised cards, shared collator, deferred input |
| 29 (folded) | `pending` treated as OK; `app=Other` merged with the unlabelled bucket; same-named apps merged across namespaces; failed discovery never retried | Wrong health roll-ups and merged groups; a failed discovery stayed failed | 825d04d: pending maps to warn, sentinel bucket key, namespace in the group key, Retry button and Refresh action |
| 30 (Important) | Containers with no reported status rendered grey (done) | A freshly scheduled pod read as complete | 4c0ee7b: amber with "waiting (not reported)" |
| 30 (Important) | The Ready more than 5 minutes warning was computed in Go on updates only, so a pod stuck not ready got no further events | The warning never appeared for exactly the stuck pods | 4c0ee7b: rows carry `notReadySince`; the UI computes the warning with a shared clock |
| 30 (Important) | Evicted could never show: Failed pods are not Ready, so the Ready rule won | Evicted pods were not flagged | 4c0ee7b: the Ready rule is skipped for Failed and Succeeded phases |
| 30 (Important) | The metrics poll was not guarded against overlapping calls | Slow calls stacked and older responses could land after newer ones | 4c0ee7b: chained timeouts and a request sequence check |
| 30 (folded) | Forbidden and 503 metrics errors, per-poll discovery, history stack leaks, column reset, container sort order | Wrong messages (permission versus not installed), wasted requests, odd back-button behaviour | 4c0ee7b: dedicated notices, discovery cached per connection (not-installed cached 5 min), forward stack cleared on type change, history cleared on close, worst-state sort |
| 31 (Important) | Test fixture did not cover TCP/gRPC probes, native sidecar init containers or containers with no status | Whole code paths in the Pod detail were untested | fd77108: fixture and assertions added |
| 31 (folded) | Clipboard could throw synchronously on older WebKit; zsh expands a leading `=`; the accelerator list could drift between Go and TS | A silent copy failure, a broken copied `kubectl` command, and a GPU that Go knows but the UI does not | fd77108: try/catch with "Copy failed" and Wails fallback, `=` quoting and always-quoted `--context`, a Go test that reads `web/src/lib/accelerators.ts` |

## 4. Performance findings

### Task 17: envtest benchmark (10k pods, local)

Warm snapshot 28-36 ms, cold first snapshot about 540 ms, heap in use 90-98 MiB (limit 300 MiB). Steady state is one active informer per connected cluster (the CRD watch), which is intended.

### Task 27: cold sync on a real cluster (gzip LIST versus WatchList)

The Task 19 live check showed cold informer sync on prod-01 taking 25-60 s for about 5.7k pods, against about 540 ms for 10k pods in envtest. Task 27 measured it read-only against prod-01 (Kubernetes v1.32.4, 35 ms round trip, client-go v0.37.1).

**Root cause.** client-go 1.37 enables `WatchListClient` by default, so every informer synced over a WatchList stream. kube-apiserver never gzip-compresses watch responses, but it does compress LIST responses over 128 KiB.

| Mode (pods, prod-01) | Wire bytes | Wall |
|---|---|---|
| LIST resourceVersion=0, gzip | 5.97 MB | 1.08 s |
| LIST resourceVersion=0, identity | 47.7 MB | 14.8 s |
| LIST limit=500, gzip (paged, goes to etcd) | 6.0 MB | 12.1 s |
| WatchList, gzip requested (server ignores it) | 48.3 MB | 19.0 s |
| WatchList, protobuf | 48.2 MB | 40.7 s |

WatchList moves about 8 times the bytes of a gzip LIST. Throttling, SSAR, transform, store and hub stages add up to under 0.4 s; JSON decode costs about 1 s for 5.7k pods.

**Fix** (`a0efbdb`): informers skip WatchList by default (`cache.Options.WatchList`, opt-in). Spec section 4.4 and the HLD were corrected in `f77dbaf`.

| Cold subscribe, prod-01 | Before | After run 1 | After run 2 (congested link) |
|---|---|---|---|
| pods (5.7k) | 24.6 s | 4.3 s | 14.5 s |
| replicasets (4.35k) | 19.1 s | 8.6 s | 12.8 s |
| nodes (81) | 7.1 s | 1.5 s | 5.7 s |

Run 2 used identical code and requests; the gzip body took 11.3 s instead of 1.2 s, so the spread is the link, not Spar. Envtest perf did not regress (warm snapshot 25-31 ms); heap after GC rose by 13-25 MiB (97-111 MiB) because a full LIST response is decoded at once. Regression tests: `TestColdSyncUsesCompressedList` (every initial LIST response is gzip on the wire, no `sendInitialEvents`) and `TestColdSyncWatchListOptIn`.

Open follow-ups: the CRD informer sync (1-4 s) runs before the first load; JSON decode could be replaced by typed protobuf informers; unpaged-LIST peak memory (about 585 MB body, 2-3 GB transient at 50k pods) is a real risk on very large clusters (see decision 33).

## 5. Scope changes

**Scope change 1 (owner, 2026-10-21 02:13): GPU-first plus multiple live contexts.** Added to Phase 1: spec sections 4.9, 4.10, 6.1, 6.2 and 11.1 (items 9-10), plan Tasks 24-26, the pane model in Task 19 and persistence in Task 22, and ADR 0006 (`docs/adr/0006-gpu-first-and-multi-context.md`), committed in `c99b7fc`. Execution order became 16, 24, 17, 18, 19, 20, 25, 21, 22, 26, 23. Task 24 (backend) and Task 25 (UI) are done; Task 26 is not started.

**Scope change 2 (owner, with Lens screenshots as a UX reference): catalog, navigation, pod table and detail, resizing, settings, GitOps and Security.** Added spec sections 6.3-6.9 and criteria 11-13, plan Tasks 27-33, and ADR 0007 (`docs/adr/0007-catalog-navigation-gitops-security-no-paywall.md`), committed in `371c976`. Phase 1 gets the catalog, hotbar, navigation tree, Pod table and detail, resizable columns, settings and kubeconfig editing, and metrics-server usage. GitOps, Security Center and cloud discovery are Phase 2. Revised order: 20, 27, 28, 29, 30, 31, 25, 21, 32, 22, 33, 26, 23. Task 28b was added mid-way as a dedicated fix; its rule is recorded in ADR 0008 (`docs/adr/0008-no-implicit-cluster-contact.md`).

## 6. Decisions made during the build

Every `Ruling:` line in the ledger, in order. Each has its cost if wrong.

1. **Event fields that reference later packages are `any`.** `Cluster`, `Columns`, `Rows`, `Added` and `Updated` on `event.Event` are `any`. `Removed` is `[]string`, `Object` is `map[string]any`, `Data` is `string`, `Lines` is `[]string`, and `Error` is `*apierr.Error`. A typed `*cluster.Info` would make an import cycle, because `cluster` imports `event`, and Task 1 predates those types. Cost if wrong: the Go side of events loses compile-time typing.
2. **Exec output in events is a `string`.** `[]byte` would be base64-encoded in JSON. The string is UTF-8 and mirrors `SessionInput`. Cost if wrong: terminal bytes that are not valid UTF-8 become replacement characters, which is acceptable for TTY text.
3. **`TestDiscoverAttachesColumns` is written and run in Task 7.** It needs Task 7's columns; Task 6 only exposes the `Columns` field. Cost if wrong: none.
4. **A source that becomes malformed keeps its last-known contexts, marked `Invalid=true` with the parse error as the message.** A source that is malformed on first load yields only a `SourceError` and no rows. Cost if wrong: stale contexts show greyed out until the file is fixed.
5. **Task 3 was implemented while Task 2 was in review.** The packages are disjoint and only one implementer writes at a time; a Task 2 fix round would have been held until Task 3 committed. Cost if wrong: concurrent git writes (not hit, since Task 2 was clean).
6. **Missing kubeconfig paths (`not_found` SourceErrors) are silently skipped by the manager. Invalid ones are kept per source.** This matches spec section 4.7, where only parse errors mark a source invalid. Cost if wrong: a mistyped explicit path in the config is not shown in the UI.
7. **Task 6 ran before Task 5.** Task 5 modifies the cluster manager that was under review, and Task 6 is independent. Cost if wrong: none.
8. **`feat/phase-1-core` was pushed to origin and is pushed after each completed task.** This followed the owner asking why no branch was pushed. `main` is untouched. Cost if wrong: commits without branch-level review are visible on GitHub (the repo is private).
9. **`BuildRow` takes `runtime.Object`, not `*unstructured.Unstructured`.** It handles Unstructured and PartialObjectMetadata, because the brief requires metadata-only rows for Secrets, and gives one entry point. Cost if wrong: a trivial signature change in Task 11.
10. **Task 12 (audit log) ran before Task 11 (hub).** Audit is independent and kept one implementer busy while Task 10 was in review. Cost if wrong: none.
11. **Consolidate to one folder.** After the graphify and docs agents finished, the `spar-phase1` worktree was removed and `feat/phase-1-core` was checked out in `~/open-source-project/spar`, with `.superpowers/` and `graphify-out/` moved across, because the owner asked twice why there were two folders. Cost if wrong: the main checkout no longer shows `main` (`git switch main` restores it).
12. **Two Task 15 minors were folded into its fix round:** a shell `exit 1` reported as an error, and a 404 triggering a pointless sh retry. Both are visible in the terminal pane and touch the same function. Cost if wrong: a slightly larger fix diff.
13. **An audit write failure after a successful mutation is logged (`slog.Error`), not returned.** A user action should not fail because the log write failed. Cost if wrong: a mutation could go unaudited, visible only in logs.
14. **Multi-cluster `Subscribe` rejects differing column headers with `invalid`.** Safer than misaligned cells. Cost if wrong: cross-cluster CRD views are blocked when versions differ (Phase 6 can relax it).
15. **`OpenExec` is refused on read-only clusters** (`forbidden`, "cluster is read-only"). Spec section 5.7 means no changes from Spar on that cluster, and a shell can change anything. Cost if wrong: the user must untag a cluster to shell into it.
16. **The tag race is fixed with a mutex-guarded accessor shared by core and the cluster manager** (an allowed edit to the `cluster` package). It was a real data race under `-race` in production paths. Cost if wrong: none.
17. **Masked-value Secret apply and the Events Secret lookup were folded into Task 16's fix round.** Applying `***` back is now `invalid`, and Events uses a metadata-only Get. Both are secret handling in the same files. Cost if wrong: a slightly larger diff.
18. **GPU-first and multi-context are Phase 1, not a later phase.** The owner asked to add them to the plan with precision. Cost if wrong: Phase 1 grows by three tasks.
19. **The accelerator glyph is in-house, with no vendor logos.** Trademark risk. Cost if wrong: the icon is less instantly recognisable.
20. **A node's requested GPUs come from an on-demand pod list with a field selector, not a cluster-wide pod informer.** This keeps memory flat on big clusters. Cost if wrong: node detail does one extra API list per open.
21. **Sidecar-init GPU summing was folded into the Task 24 fix round.** Same functions, user-visible GPU counts. Cost if wrong: none.
22. **One active informer per connected cluster (the CRD watch) in steady state is intended.** The core needs it for discovery refresh (spec section 4.6); acceptance criterion 7 is per GVR. Cost if wrong: one extra watch per connected cluster.
23. **Cheap Task 17 minors were folded into its fix round:** deferred envtest stop on panic, `t.Cleanup` for namespaces (`-count=2`), no `require` inside `Eventually`, a dead import, and bumping `apiextensions-apiserver` to v0.37.1. Test hygiene in the same files. Cost if wrong: none.
24. **AMD family label `AI` with no product maps to CDNA** (folded into Task 24 round 2). The AMD labeller uses `AI` for Instinct/CDNA. Cost if wrong: non-Instinct AMD hardware is mislabelled CDNA.
25. **Task 18 foundation minors were folded into its fix round:** emit after shutdown, Monaco re-export and slim imports, optional snapshot fields, `ObjectRef` JSON tags, bundle id and favicon. Foundation contracts are cheaper to fix now. Cost if wrong: a larger fix diff.
26. **A loading ("syncing") state is required.** A blank "0 items" for 25 s reads as broken. Cost if wrong: none.
27. **TanStack Table v9 is accepted, with Spar's own comparators.** Cost if wrong: API churn in later UI tasks.
28. **Task 19 minors M4 and M6 were folded in:** key reset on gvr/cluster change with sort and hidden columns on `Pane`, and buffer eviction that never drops the subscription's own snapshot. Downstream tasks depend on them. Cost if wrong: none.
29. **Investigate cold sync as a dedicated backend perf task after Task 20** (this became Task 27), measuring list, watch-init and SSAR timings against prod-01. Cost if wrong: poor first-load UX on large clusters.
30. **Catalog, navigation, Pod table and detail, resizing and settings are Phase 1; GitOps, Security Center and cloud discovery are Phase 2.** Phase 1 was already large, and Phase 2 already holds Helm and port-forward that these depend on. Cost if wrong: the owner waits a phase for Argo/Flux/Security.
31. **Basic metrics-server usage moved to Phase 1** (Pod CPU and Memory columns and detail). The owner wants CPU and Memory visible in the Pod list now. Cost if wrong: small, a read-only API.
32. **The Lens screenshots are a UX reference only.** Own code, icons and wording; no vendor logos (ADR 0001, 0007). Cost: none recorded.
33. **Unpaged-LIST peak memory is a follow-up, not a blocker** (Task 27). The owner's largest cluster is about 5.7k pods. The later fix is to switch an informer to WatchList above an object threshold, or per-cluster config. Cost if wrong: a memory spike on very large clusters.
34. **Product rule: Spar never contacts a cluster or runs its credential plugin without an explicit user action.** Restored panes show a Connect placeholder. Interactive SSO flows and production clusters make silent connects unsafe. Cost if wrong: one extra click after restart.
35. **The hotbar chord is ⌥⌘1-9.** ⌘⇧3/4/5 are macOS screenshot keys. Cost if wrong: different muscle memory than Lens.
36. **The not-connected error uses the existing code `unreachable`,** with the message "not connected; connect it first". The error-code set is fixed by a global constraint. Cost: none recorded.
37. **A mid-session 401/403 sets `auth_expired` and stops that cluster's informers (Task 28b),** because reflectors re-listing would re-run the exec plugin with no user action, breaking the binding rule. Cost if wrong: one reconnect click after token expiry.
38. **One plugin run per 401 inside client-go's RoundTrip is an accepted, documented residual.** It cannot be prevented without forking client-go's exec authenticator, and informers stop immediately after. Cost if wrong: a single SSO prompt at expiry time.
39. **Task 29 minors were folded in:** pending to warn, bucket and namespace collisions, discovery retry and refresh, and a large-discovery test. Cost if wrong: none.
40. **Task 30 minors M5-M10 were folded in:** forbidden-metrics notice, discovery caching, forward stack, history cleanup, column reset and container sort. Cost if wrong: none.
41. **Task 25 minors M1-M5 were folded in:** MIG aria, unit labels, stale summary cache, notReady source and the Pod GPUs column MIG mixing. The same fix round made `PodResources` the single source for Pod totals. Cost if wrong: a larger fix diff.

## 7. Deferred minor findings

Grouped by task. **Fixed** means a later task's brief, findings or report resolved it. **Open** means nothing in the ledger or reports shows it fixed. **Unverified** means it was carried to a later task but no report confirms it. Items marked **carry** were assigned to a later task's brief.

**Task 1**
- Makefile `setup-envtest@latest` is unpinned. **Fixed** in Task 17 (pinned to v0.25.2).
- `apierr` `FromK8s` and `As` return a typed-nil `*Error` for nil input. **Open.**
- `context.Canceled` maps to `internal`. **Open.**
- `event` `any` fields with `omitempty` drop only nil, not empty slices. **Open.**

**Task 2**
- An empty Config saves `null` fields. **Open.**
- `Dir()` does not tighten an existing looser `~/.spar` (global constraint says 0700). **Open**, for the final review to decide.
- No directory fsync after rename. **Open.**

**Task 3**
- Folder expansion skips symlinked kubeconfigs (ConfigMap mounts). **Open.**
- `os.IsNotExist` instead of `errors.Is(fs.ErrNotExist)`. **Open.**
- `RESTConfigFor` returns a raw error. **Fixed**: Task 16 checked that errors flow through `Connect` classification into `apierr`. Residual, **open**: a missing context reads as `unreachable`, not `invalid` (Task 16 minor).

**Task 4**
- The retry timer select can fire after stop or after Reload re-adds the context. **Open.**
- Dial uses the caller's context. **Open.**
- The hang test asserts only the error code, and sleeps 5 s, not 30 s. **Open.**

**Task 5**
- A 150 ms sleep stands in for watcher readiness. **Open.**
- Symlink targets edited in place are not seen; a recreated directory source is not re-watched. **Open.**
- No catch-up Reload after the watches are registered. **Open.**
- Cosmetic: the fix commit subject lost a word. **Open (cosmetic).**
- `TestWatcherNoReloadAfterCancel` exercises the guard only probabilistically. **Open.**

**Task 6**
- Index without length check; `Columns`/`Verbs` JSON `null`; sort ties on Kind. **Fixed** in Task 7.
- Category ignores group. **Open.**
- No separate failing-test step (process). **Open (process).**

**Task 7**
- `events.k8s.io` Event has no columns; `Discover` loop variable `d` shadows; `ColumnsFor` returns the shared builtin slice; `Init:ExitCode:`/`Init:Signal:` classify as pending; float64 values render as `1e+06`. **Open.**
- Row path must cache `ColumnsFor` per type (carry to Task 11/16). **Unverified.**

**Task 8**
- Handlers not removed on `Handle.Release` (carry to Task 11). **Fixed**: the Task 11 hub calls every handler `remove()` before Release.
- `m.conns` is called under the cache lock (carry to Task 16). **Fixed** (documented): Task 16 recorded the lock order `loadMu`, then `cache.Manager.mu`, then `cluster.Manager.mu`. A residual latency coupling with `SetTags` file I/O is **open** (Task 16 minor).
- Stale `lastErr` after an RBAC grant; Shutdown during a wait returns the old error; `Acquire` can return a handle on a stopped informer; grace tests use a 20 ms sleep. **Open.**

**Task 9**
- Minors only; none were recorded because the reviewer output was garbled. **Unverified.**

**Task 10**
- Resync after overflow must be built from the store after Flush (carry to Task 11). **Fixed** (`OverflowEmitsResync` test in Task 11).
- Hub must skip rows with an empty Key (carry to Task 11). **Unverified.**
- UI must treat resync as replace (carry to Task 19). **Unverified.**
- `NewCoalescer(limit<=0)` overflows immediately; missing coalescer edge tests. **Open.**

**Task 11**
- Headers from the first cluster only (carry to Task 16). **Fixed**: multi-cluster header check in Task 16.
- `SubscribeObject` skips Scopes and may start a second watch; no goroutine-leak test; an empty name gives `not_found` instead of `invalid`. **Open.**

**Task 12**
- `NewFileLogger` does not create the parent directory (carry to Task 16). **Fixed**: Bootstrap uses `config.Dir()` first; write failures are logged.
- Chmod-on-existing-file path untested; concurrency test entries identical. **Open.**

**Task 13**
- `Start` after `CloseAll` races (carry to Task 16). **Fixed**: `closed` flag and `TestStartAfterCloseAllIsClosedImmediately`.
- Recovered panic stack not logged; emitter panic not guarded. **Open.**

**Task 14**
- Pending batch dropped on cancel (document); `TrimSuffix \r` mostly a no-op. **Open.**

**Task 15**
- CodeExitError 126/127 with no stdout could be a missing shell and is now a normal end. **Open**, verify in Task 23 e2e.
- Live check: does the OCI "no such file" message print to stdout before the error (would block fallback). **Open**, Task 23.
- Input typed between attempts hits a closed pipe; resize in the re-bind gap is lost until the next; the isolation test has no timeout. **Open.**

**Task 16**
- Missing context reads as `unreachable`; `CloseAll` timeout should call `c.cancel()` first; CRD watch retry without RBAC stalls `ListResourceTypes` every 30 s; read-only Delete test should assert no delete action; Delete without UID precondition; `cache.Manager` calling `cluster.Get` under its mutex while `SetTags` does file I/O. **Open.**
- Resource-type and CRD cache not reset on kubeconfig reload. **Open (Phase 1 known limitation).**
- `ops.TestLogsFlushOnInterval` possible flake under heavy `-race` load. **Open**, watch in CI.

**Task 17**
- WatchList detection reported "unknown" (log noise). **Likely fixed** by Task 27 (`SyncTiming` now reports `WatchList`). **Unverified.**

**Task 18**
- Makefile `wails` path ignores GOBIN; dev-only HMR listener leak in `main.tsx`. **Open.**
- CSP versus Wails IPC was reasoned, not tested; verify on the built app in Task 23. **Open.**

**Task 19**
- Rows sorted twice per batch; evicting the oldest delta under more than 10k buffered events leaves a silent gap. **Open.**
- GPUs numeric sort (carry from Task 24). **Fixed**: integer columns sort numerically; Nodes GPU sort checked live.
- Bulk delete must filter selected keys against `state.byKey` (carry to Task 20). **Unverified.**

**Task 20**
- ConflictDialog ignores object-deleted; re-mask a revealed Secret on read-only; filter last-applied from Overview chips; lazy YAML tab (carry to Task 31). **Fixed** in Task 31 (`fd77108`/`18d6700`).
- Bulk-delete retry should resend only failed targets (carry to Task 31). **Unverified.**
- Bulk delete passes each name as the backend confirm token (Phase 2 backend bulk-confirm). **Open.**
- A stale informer event with an older RV can raise a false "Changed on server". **Open.**

**Task 24**
- Node GPUs column as string "8/8" must sort numerically (carry to Task 25). **Fixed** (Task 19 numeric sort).
- `NodeAccelerator` recomputed 3 times per row; `shortProduct` leaves GKE names lowercase. **Open.**
- The sidecar rule is duplicated in `effective()` and `podGPUsText`. **Open** (Task 25 removed the TS copy only).

**Task 25**
- `usePodResources` key includes resourceVersion, causing a "Loading..." flash per status update; `syncSummaryCache` is installed only in `ClusterTree`; `cache.Peek` does not check the entry's conn is current (carry to Task 21/22). **Open.**

**Task 27**
- `Pages` counts failed LISTs; `SyncTiming.SSAR` doc should say per-subscribe; CRD informer serial before first load; JSON decode about 1 s. **Open.**

**Task 28**
- Alt+→ also expands a tree node. **Open.**

**Task 28b**
- Two test waits without a timeout (`cache/manager_test.go` `<-hold`/`<-acquired`, core `authexpiry_test`). **Open**, for the final review or Task 23 CI.

**Task 29**
- Clear selection on cluster change (carry to Task 30). **Fixed**: `patchPane` clears a selection whose cluster differs.
- Non-CRD types outside the fixed list (aggregated APIs, admission policies, flowcontrol) are not listed. **Open.**
- Live prod-01 nav check (network was unreachable). **Open.**

**Task 30**
- A transient non-503 discovery error is cached as "not served" for 5 minutes; the warning sort order refreshes only on re-sort. **Open.**

**Task 21**
- Not yet independently reviewed; no live check. **Open.**
- Download uses a Blob and `<a download>`; Wails v2's JS runtime has no save dialog, so this may not work in WKWebView and could need a Go-side binding. **Open.**
- ⌘J now uses only the platform's primary modifier (⌘ on macOS, Ctrl elsewhere), so the terminal keeps ⌘/Ctrl+J for the other one. ⌘W closes the active tab only when focus is in the dock and not in an input or terminal. **Decision.**
- The "[session ended]" line is written only by a terminal that is mounted when the session ends; the banner above shows the reason either way. **Open (minor).**
- Task 25 carry-overs (`usePodResources` flash, `syncSummaryCache` scope, `cache.Peek` conn check) were not addressed in Task 21; carry to Task 22. **Open.**

**Task 32**
- Column widths are stored per resource type (`group/resource`, any version) at the store level, not per pane, so all panes share them and they survive type switches. **Decision.**
- No separate `useResizable` hook (the plan listed one); the pointer and key logic lives in `Splitter`. **Decision.**
- Auto-fit measures only rendered (virtualised) rows. **Open (minor).**
- Not yet independently reviewed; no manual drag check in the desktop app. **Open.**

**Task 22**
- Live clusters are not persisted or reconnected on launch: reconnecting would run credential plugins without a click (ADR 0008). Panes keep their cluster and show the Connect placeholder. **Decision.**
- "Filters per type" are not stored separately; each pane's own filters persist with the pane. Pane history is not persisted. **Decision.**
- Keymap and palette actions reach the detail panel through `state/intents`; the panel applies the same guards as its buttons. "Reveal secret…" opens the YAML tab, where the existing confirm step reveals. **Decision.**
- Object jumps in the palette list only after typing, at most 50, to keep thousands of rows out of the DOM. **Decision.**
- Plain keys run in the bubble phase after component handlers; Enter is ignored on buttons, tabs, tree items and separators. **Decision.**
- Task 25 carry-overs (`usePodResources` flash, `syncSummaryCache` scope, `cache.Peek` conn check) are still open. **Open.**
- No independent review; no keyboard-only walkthrough or informer-drop check in the desktop app (acceptance criterion 7). **Open.**

**Task 23**
- Bug found by the kind e2e and fixed: shell input sent right after `OpenExec` returned (before the exec stream had started) was refused with "session does not accept input", so a first keystroke typed quickly was lost. Exec sessions now buffer early input (up to 64 KiB) and replay input sent before any output into the `/bin/sh` fallback when bash is missing. Input goes through a per-attempt queue so `SessionInput` never blocks on the pipe. Regression test in `internal/ops`. **Fixed.**
- Go e2e on kind (`test/e2e`, tag `e2e`): logs follow in order, exec echo and clean close, bash to sh fallback. All pass locally (kind, Colima). **Done.**
- Playwright smoke (`web/e2e`) drives the real app through `wails dev` with an isolated `SPAR_HOME` whose only source is the kind cluster: connect, Pods via ⌘K, details tabs, YAML, Logs streaming, Nodes and back. Passes locally. **Done.**
- CI (`.github/workflows/ci.yml`): go (lint, race tests, envtest), web, e2e (kind, Go e2e, Playwright under xvfb), build on macOS only (Ubuntu and Windows builds dropped at the owner's request). First GitHub run after a stuck-Actions fix (toggling the repo's Actions setting). **Done.**
- The Phase 1 acceptance walkthrough (spec §11.1) against real clusters is not done. **Open.**

**Task 26**
- Splits live in the existing `Workspace` (no separate `SplitWorkspace`/`PaneHeader` files): up to 4 panes in one direction (side by side or stacked, the last split's direction), resizable to at least 360 px; each pane header keeps its own cluster, health, production accent and read-only tag, plus a close button. **Decision.**
- Merged compare: `startCompare` probes one multi-cluster `Subscribe`; on success the pane gets `compareClusters` (with a Cluster column and a "Comparing N clusters" bar); on `invalid` it opens linked panes side by side (max 4). Linked panes share type, namespaces and search. **Decision.**
- The live set stays in the cluster store (Task 28); ⌘-click in the catalog toggles it without moving panes. Not persisted (ADR 0008). **Decision.**
- Cross-cluster diff (`ObjectDiff`, palette "Compare with…") normalises both YAMLs (`normalizeForDiff`, new `yaml` dependency) and never reveals Secrets. **Decision.**
- Owner requests folded in: the detail panel shows only when the focused pane has a selection; UI text size (80-150%) with ⌘= / ⌘- / ⌘0, palette commands and Settings → General, saved with the workspace. Monaco and xterm keep their own px font sizes. **Decision.**
- `ClusterOverview` GPU inventory test failed once in a full run and passed on reruns. **Open (flaky).**
- No independent review; no manual check on three live clusters. **Open.**

**Task 33**
- Backend: `core.API` gains `GetSettings`, `SaveSettings`, `ListKubeconfigFiles`, `ReadKubeconfig`, `WriteKubeconfig`, `RenameContext`, `DeleteContext`, `SetContextNamespace` (31 methods). Writes are limited to files the configured sources already list (`forbidden` otherwise, `..` cleaned), validated with `clientcmd.Load` (`invalid`), keep `<file>.bak` at 0600, write atomically at 0600 (to the symlink target), reload the cluster list and are audited as `kubeconfig-write` (refusals too). **Decision.**
- `SaveSettings` validates bounds (grace 10-3600 s, log buffer 1,000-1,000,000 lines, metrics poll 5-600 s, absolute sources) and applies live: sources reload the catalog and restart the file watcher; informer grace applies to informers released afterwards. Nothing reconnects. **Decision.**
- Theme stays a UI preference in the workspace (Task 22), not in `config.yaml`. **Decision.**
- Folder sources now skip `*.bak` files so backups never show as duplicate contexts. **Decision.**
- Log buffer size applies to log tabs opened after a save. **Open (minor).**
- No independent review; no `make dev` check that editing a source file reloads the cluster list. **Open.**

**Task 31**
- Wails clipboard `ok === false` branch untested; events loaded twice (overview and tab); `MetricsSlot` polls the whole namespace for one Pod. **Open.**

**Post-merge reviews (Tasks 21, 22, 23, 26, 32, 33; branch `fix/phase-1-reviews`)**

One independent reviewer per task read the merged code on disk. Important findings fixed:
- 21: Hiding the dock (⌘J) unmounted every pane, so terminals rebuilt from a trimmed backlog and log views lost search and follow state. The dock is now hidden, not unmounted. **Fixed.**
- 21: Terminal keystrokes were wired before the backlog replay finished, so xterm's answers to query sequences in the replay reached the shell as input. Input is now wired in the replay's write callback. **Fixed.**
- 22, 32: The saved workspace was checked only loosely. A wrong-typed `search`, `hiddenColumns`, `sort`, `locked` or `view`, duplicate pane ids, a malformed dock tab, or bad `columnWidths`, `paneSizes` or `navExpanded` values reached the stores and could break the first render. Every restored field is now validated; bad sizes are dropped and column widths clamped. **Fixed** (tests added).
- 22: A dark theme flashed white before React applied it. `index.html` now sets the class before first paint. **Fixed.**
- 32, 26: Separators had no `aria-valuenow` until first resized. The splitter measures on focus. **Fixed.**
- 32: A stored dock height or detail width larger than the window squeezed the workspace to nothing. They are capped at 70% and 60% of the window. **Fixed.**
- 26: Panes could shrink below 360 px, and a sized pane could push the others off-screen. Every pane keeps `MIN_PANE_SIZE`; stored sizes shrink to fit and the workspace scrolls. **Fixed.**
- 26: ⌘-click to drop a cluster from the live set kept the backend connection and left its panes on an empty Connect placeholder. It now disconnects, like the Disconnect action. `dropLive` is removed. **Fixed.**
- 26: Side-by-side compare with too few free panes showed a subset of the picked clusters and closed the dialog as if it worked. It now refuses with the pane limit, leaves panes unchanged, clears stale `compareClusters`, and link-group ids no longer repeat across launches. **Fixed** (test added).
- 26: Back and forward (⌘[ / ⌘]) did not apply to linked panes, so they fell out of step. **Fixed.**
- 33: Concurrent kubeconfig edits (rename, delete, namespace, file save) could drop each other's changes. Edits are serialised (`Manager.editMu`, taken before `mu`). The new test fails without the lock. **Fixed.**
- 33: Concurrent `SaveSettings` calls could leave the live sources different from `config.yaml`. Serialised with `Core.saveMu`. **Fixed.**
- 33: Unsaved edits in the kubeconfig editor were lost on file switch, tab switch, Cancel, Esc or close. The files tab stays mounted, and switching file or closing asks to keep editing or discard. **Fixed** (test added).
- 33: A refresh error after a successful settings save read as a failed save. Refresh is now best effort. **Fixed.**
- 23: golangci-lint ran `latest` in CI; pinned to v2.15.0. The README Playwright command did not run from the repo root, and the CI description was wrong. Playwright no longer reuses a running `make dev`, which has the developer's real clusters. **Fixed.**
- 23: The build matrix covers macOS only, not ubuntu and windows as the plan says. Dropped at the owner's request. **Decision.**

Deferred minors (open):
- 21: Dock tablist roles and arrow keys; ⌘W closes a live shell without asking; log scroller and terminal lack accessible names; input and resize errors are swallowed; orphan session events are unbounded while an Open call is pending.
- 22: ⌘⇧D and ⌘, do not work while focus is in an input, editor or terminal; the debug panel has no live region or Esc.
- 23: Exec early-input backlog can lose a keystroke in the bash-to-sh switch, keeps appending after the cap, and ignores the replay enqueue error; `make build` has no flags hook; `dev-server.sh` leaks its temp dir when kind is missing; actions are pinned to majors, not SHAs; e2e pods use the default restart policy.
- 26: The merged-compare probe streams a full snapshot; the cross-cluster diff has no test that Secrets stay masked (backend masks them); no UI sets `locked`.
- 32: The collapsed detail splitter still resizes; every column-drag move updates the store.
- 33: Empty or context-less kubeconfig content is accepted (a .bak is kept); audit entries do not say which context changed; reads are not audited; rename and namespace edits rewrite the file without comments; changing a connected context's namespace disconnects it.

**Spec drift flagged by the HLD (closed on `fix/phase-1-complete`)**
- On-disk discovery cache (spec §4.6): preferred resources are cached in `~/.spar/cache/discovery/<cluster>/<crd-set>.json` (0600, atomic). The file name is keyed by every CRD's uid and resourceVersion, so CRD changes made while Spar was closed are seen; aggregated APIs are re-read after 6 h. Used only while the CRD informer runs. Standard library only (client-go's disk client would add three modules). **Fixed** (test added).
- `MarkDegraded` now has a caller: an informer refused with 403 (RBAC) marks its cluster degraded with "access denied to <resource> (RBAC)", only while that connection is current (`cache.Options.OnForbidden`). **Fixed** (test added).
- Shell order: kept bash then sh (bash is the better shell when present); the spec now says so. The spec's "custom command" is added: Run command on each container opens the dock with that command (for images with neither shell), kept for Reconnect and the saved layout. **Decision + Fixed.**

**Phase 1 completion minors (closed on `fix/phase-1-complete`)**
- ⌘W no longer closes a live shell tab (its close button still does). **Fixed.**
- ⌘, and ⌘⇧D work while focus is in an input, editor or terminal. **Fixed.**
- Cross-cluster diff: test that neither side asks to reveal a Secret. **Fixed.**
- A kubeconfig save with no contexts is refused (remove the source instead). **Fixed.**
- Kubeconfig audit entries name the change (`path#rename:a->b`, `#delete:x`, `#namespace:x=ns`). **Fixed.**
- Exec early-input backlog stops at the cap instead of keeping later chunks after a gap. **Fixed.**
- `dev-server.sh` removes its temp dir and explains when the kind cluster is missing; e2e pods use `RestartPolicy: Never`. **Fixed.**
- Double-clicking the title bar zooms the window (the webview covers the hidden native title bar, so macOS never saw the double-click). **Fixed** (owner report).
- `TestUnauthorizedWatchErrorMarksAuthExpiredAndStopsInformers` failed once in a full run and passed 3/3 alone with and without these changes. **Open (flaky).**


## 8. Incidents and process notes

- **Usage-limit pauses and resumes.**
  - During Task 16 fix round 1 the original opus implementer hit the usage limit (reset 04:20) before making any change. The tree was clean, and a fresh sonnet implementer took the round with `task-16-fix1-findings.md`.
  - Resumed at 04:21 after the limit: the Task 24 reviewer and the Task 17 implementer were resumed through SendMessage with the tree clean at `daa1c69`.
  - Resumed at 14:56 after a usage limit: the Task 20 implementer was resumed (Overview done; YAML and Events next) and told to leave a kind-specific Overview slot.
  - Resumed at 05:50 after a usage limit: the Task 31 implementer and the docs agent were resumed.
  - Final pause: by the owner at 11:23 IST on 2026-10-21, with Task 21 mid-implementation (see the Paused note at the top).
- **Consolidating the worktree into one folder.** Work started in a separate worktree (`spar-phase1`). The owner asked twice why there were two folders. After the graphify and docs agents finished, and after the Task 11 review, the worktree was removed and `feat/phase-1-core` was checked out in `~/open-source-project/spar`, with `.superpowers/` and `graphify-out/` moved (excluded through `.git/info/exclude`). Paths in the ledger, briefs and reports were rewritten. Task 13 was the first task in the consolidated folder.
- **Unexpected cluster connections and the Nebius browser login.** During the Task 28 dev check, four clusters connected without an explicit click, and the Nebius exec plugin launched a browser login. Two causes were found: `core.conn()` connected implicitly on any cluster-scoped API call (likely triggered by pane and focus state persisted from earlier dev runs), and the manager's background retry re-ran credential plugins. Task 28's fix round removed implicit connects and background retry for exec and auth-provider contexts. A second gap (a mid-session 401 making reflectors re-run the plugin) was closed by Task 28b. The binding rule is recorded in ADR 0008 and spec section 6.3.
- **The user's Spar.app was stopped by a rebuild.** After the Task 28 fix round the owner's `Spar.app` (PID 83916) was no longer running, most likely because a rebuild replaced the bundle. To stop this, a separate **Spar Preview** app was created at `~/Applications/Spar Preview.app`, built from a detached worktree (`~/open-source-project/spar-preview`) at origin `feat/phase-1-core`. It is refreshed after each completed task with `.superpowers/refresh-preview.sh`, so builds no longer touch the owner's own app.
- **Docs process.** The HLD went stale after `d875141` (UI tasks marked Planned, no catalog or auth-expiry content), so a docs refresh agent updated the HLD, README and ADR 0008 (`1b93343`). The standing rule since then: refresh the HLD and README together with the build log after every task. Task 25's docs commit (`ecc529d`) lacked the `PodResources` method row, which this pass added.
- **Review reliability notes.** Task 9's reviewer output was partly garbled by compression; no Critical or Important finding was reported. Task 6 had no separate failing-test step.

## 9. How to run it

Prerequisites: Go, Node and npm, the Wails v2 CLI (v2.17.0, installed with `go install`), `golangci-lint`, and for integration tests the envtest assets (fetched by `make envtest-assets`).

```
cd ~/open-source-project/spar
make test            # go test ./internal/...
make lint            # golangci-lint run ./...
make test-envtest    # integration suite against a real kube-apiserver
make perf            # 10k-pod snapshot benchmark
npm --prefix web ci && npm --prefix web test      # UI tests (305 at Task 23)
make dev             # Wails dev app with hot reload (use a scratch kubeconfig; it shows every context it finds)
make build           # cmd/spar/build/bin/Spar.app
```

`make test-e2e` exists but there is no e2e suite yet (Task 23). The `test/live` measurements need `SPAR_LIVE_CONTEXT=<context> go test -tags live -count=1 -v ./test/live/` against a reachable cluster; they are read-only.

### Resuming development

1. `cd ~/open-source-project/spar && git status`. Expect branch `feat/phase-1-core` with Task 21 committed (`e7bc50e`) and its docs commit on top.
2. Read the ledger `.superpowers/sdd/2026-10-20-phase-1-core-desktop/progress.md` (the last entry is the Task 21 DONE line).
3. Review Task 21 (`ecc529d..e7bc50e`) and do its live check before starting Task 32. Carry the Task 25 deferred items (see section 7) into Task 22.
4. The loop for each task: implementer writes tests first, then code; an independent reviewer checks the commit range; Critical and Important findings go to a fix round with a re-review; minors go into the ledger. Then update the build log, HLD and README, push, and refresh the preview.
5. Remaining: then the final whole-branch review. Merge draft PR #1 only after that review and the owner's approval.
