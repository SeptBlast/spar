# Spar Phase 1 build log

- Branch: `feat/phase-1-core` (GitHub: https://github.com/SeptBlast/spar/tree/feat/phase-1-core)
- Plan: `docs/superpowers/plans/2026-10-20-phase-1-core-desktop.md`
- Last updated: 2026-10-21 11:11 IST

Each task in the plan goes to one builder agent, which writes the tests first and then the code. When the builder finishes, an independent reviewer checks the commit range against the spec and for code quality. If the reviewer finds a Critical or Important problem, the builder gets a fix round and a second review follows. Minor findings are written into the ledger as deferred, and some are carried into a later task's brief. Only one agent writes to git at a time, so a fix round is held until the other agent's task has committed. The branch is pushed to origin after each completed task.

Progress: Tasks 1-20, 24, 25, 27-31 and 28b are done (27 of 33 plan tasks). Task 21 (logs and terminal dock) is in progress. Draft PR: https://github.com/SeptBlast/spar/pull/1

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
| 21 | Bottom dock: logs and terminal | not started | - | - |
| 22 | Command palette, keyboard, persistence, theme, debug panel | not started | - | - |
| 23 | kind e2e, Playwright smoke, CI, developer docs | not started | - | - |
| 24 | Accelerator model, GPU columns, resource summaries (backend) | done | daa1c69, b5a2621, 97e9524 | 2 fix rounds (MIG units; untrusted family labels; paged pod list; whole-token product matching; scheduler sidecar rule) |
| 25 | GPU-first UI (icon, resources card, cluster overview) | done | 82a905f, 0fc5849 | 1 fix round (pod totals single-sourced in backend PodResources incl. sidecars, overhead and unbounded limits; MIG labelling; stale summary cache) |
| 26 | Multiple live contexts (split panes, compare, cross-cluster diff) | not started | - | - |
| 27 | Cold-sync performance on real clusters | done | a0efbdb | clean. Root cause: WatchList initial sync is uncompressed (48 MB vs 6 MB gzip LIST). prod-01 cold pods 24.6s → 4.3s |
| 28 | Cluster catalog tree and hotbar | done | 2342fdf, 4b046e8 | 1 fix round (Critical: background retry re-ran SSO credential plugins; implicit connects removed; ⌥⌘1–9 hotbar; keyboard-accessible tree) |
| 29 | Per-cluster navigation tree (incl. Applications, Device Resources) | done | 6ff8d0b, 825d04d | 1 fix round (panes follow explicit activations only; incremental Applications grouping; discovery retry) |
| 30 | Pod table: container circles, QoS, links, metrics-server usage | done | f59f572, 4c0ee7b | 1 fix round (waiting state, live not-ready warning, evicted warning, guarded metrics polling) |
| 31 | Rich Pod detail | done | 18d6700, fd77108 | 1 fix round (fixture coverage for sidecars and probes; safe clipboard and quoting; accelerator list sync test) |
| 32 | Resizable columns, detail panel, dock | not started | - | - |
| 33 | Settings and in-app kubeconfig editing | not started | - | - |

Notes:
- Task 6 had no separate failing-test step (recorded as a process minor).
- Task 9's reviewer output was partly garbled by compression. No Critical or Important finding was reported.
- Task 11's hub commit reports 12 tests (7 from the brief, 5 extra), passing under `-race`, and a mutation check where removing the `isInInitialList` skip made a test fail.
- Other commit on the branch: 6fc6a55 `chore: ignore .superpowers scratch directory`.

## 2. Package map

All packages are under `internal/`. Dependencies are the in-repo imports in non-test files.

| Package | What it does | Depends on |
|---|---|---|
| `apierr` | Error model: Kubernetes errors map to coded errors (`not_found`, `forbidden`, `internal`, and so on) | none |
| `event` | Event types and payloads sent from the core to the UI. Fields that would reference later packages are typed `any` to avoid import cycles | `apierr` |
| `config` | Loads and saves `~/.spar/config.yaml` (cluster tags and settings) | `apierr` |
| `cluster` | Loads contexts from kubeconfig files and folders. The connection manager dials, probes and tracks health state with backoff retries. A file watcher reloads contexts on kubeconfig changes | `apierr`, `config`, `event` |
| `resources` | Discovery registry (categories, CRD marking, sorting). Builtin and CRD printer columns. Status classification | `apierr` |
| `cache` | Ref-counted dynamic informers per cluster and resource, with an idle grace period and a strip transform. Scope selection (namespace or cluster-wide) using SelfSubjectAccessReview | `apierr`, `cluster`, `resources` |
| `stream` | Query matcher and row builder, a change coalescer that batches updates, and the subscription hub (snapshot, batched deltas, resync on overflow) | `apierr`, `cache`, `cluster`, `event`, `resources` |
| `audit` | Append-only JSONL audit logger | none |

Not written yet: session registry, log streaming, exec, core API (Tasks 13-16).

## 3. Bugs caught by review

| Task | Problem | Why it mattered to a user | Fix commit |
|---|---|---|---|
| 4 (Critical) | A hanging exec credential plugin was not bounded by the probe timeout. client-go runs the plugin command without a context inside RoundTrip, so the dial and probe could block forever | A cluster whose kubeconfig uses a stuck auth plugin would hang its connect attempt and never reach a failed or retry state. The UI would show it connecting indefinitely | 6d036f0: dial and probe are wrapped in an outer time bound (goroutine plus timer) set by `ProbeTimeout`; added `TestHealthExecPluginHangIsBounded` |
| 4 (Important) | A `Connect` that finished after `Close` stored the connection, set state and emitted events on a closed manager | A cluster could show as connected, with events firing, after the manager was shut down | 6d036f0: `Connect` after `Close` returns an `internal` "manager closed" error and leaves the state Disconnected |
| 5 (Important) | The debounce timer could win the select after the context was cancelled, so `Reload` ran after the watcher was cancelled | Kubeconfig reloads and their events could happen after the watcher was stopped | d954c70: the timer case checks `ctx.Err()` before `Reload`; added `TestWatcherNoReloadAfterCancel` |
| 5 (Important) | The debounce test depended on wall-clock timing and was flaky under load | A flaky test hides real failures and blocks the build | d954c70: debounce is an overridable field on the manager (zero means the 300ms default), and the test uses a wider margin |
| 7 (Important) | A shared `*jsonpath.JSONPath` used for CRD printer columns is not goroutine-safe. Hub handlers on different subscriptions can call it at the same time | Concurrent subscriptions to the same CRD could corrupt or race on column values | ea44ce0: a mutex in the closure around evaluation and formatting; added `TestCRDColumnValueConcurrentSafe` |

Caveat on Task 7: the new test did not trigger a race report against the unfixed code in the implementer's single run, so it is a regression guard and not a proven reproducer.

## 4. Decisions made during the build

Each decision is a controller ruling from the ledger, with its cost if wrong.

1. **Event fields that reference later packages are `any`.** `Cluster`, `Columns`, `Rows`, `Added` and `Updated` on `event.Event` are `any`. `Removed` is `[]string`, `Object` is `map[string]any`, `Data` is `string`, `Lines` is `[]string`, and `Error` is `*apierr.Error`. A typed `*cluster.Info` would make an import cycle, because `cluster` imports `event`, and Task 1 predates those types. Cost if wrong: the Go side of events loses compile-time typing.
2. **Exec output in events is a `string`.** `[]byte` would be base64-encoded in JSON. The string is UTF-8 and mirrors `SessionInput`. Cost if wrong: terminal bytes that are not valid UTF-8 become replacement characters, which is acceptable for TTY text.
3. **`TestDiscoverAttachesColumns` is written and run in Task 7.** It needs Task 7's columns. Task 6 only exposes the `Columns` field. Cost if wrong: none.
4. **A source that becomes malformed keeps its last-known contexts, marked `Invalid=true` with the parse error as the message.** A source that is malformed on first load yields only a `SourceError` and no rows. Cost if wrong: stale contexts show greyed out until the file is fixed.
5. **Task 3 was implemented while Task 2 was in review.** The packages are disjoint (`internal/config` and `internal/cluster`) and only one implementer writes at a time. If Task 2 needed a fix round, it was held until Task 3 committed. Cost if wrong: concurrent git writes (not hit, since Task 2 was clean).
6. **Missing kubeconfig paths (`not_found` SourceErrors) are silently skipped by the manager. Invalid ones are kept per source.** This matches spec section 4.7, where only parse errors mark a source invalid. Cost if wrong: a mistyped explicit path in the config is not shown in the UI.
7. **Task 6 ran before Task 5.** Task 5 modifies the cluster manager that was under review, and Task 6 is an independent package, so this avoided a fix-round collision. Cost if wrong: none, because Task 5 does not depend on Task 6.
8. **`feat/phase-1-core` was pushed to origin and will be pushed after each completed task.** This followed a question from the project owner about why no branch was pushed. `main` is untouched. Cost if wrong: commits that have not had a branch-level review are visible on GitHub (the repo is private).
9. **`BuildRow` takes `runtime.Object`, not `*unstructured.Unstructured`.** It handles both Unstructured and PartialObjectMetadata, because the brief requires metadata-only rows for Secrets, and it gives one entry point. Cost if wrong: a trivial signature change in Task 11.
10. **Task 12 (audit log) ran before Task 11 (hub).** Audit is an independent package and kept one implementer busy while Task 10 was in review. Task 11 needed Task 10 reviewed first. Cost if wrong: none.

## 5. Deferred minor findings

Items marked **carry** are assigned to a later task's brief.

**Task 1**
- Makefile `setup-envtest@latest` is unpinned. Pin it when Task 17 uses it.
- `apierr` `FromK8s` and `As` return a typed-nil `*Error` for nil input. Document the typed-nil trap.
- `context.Canceled` maps to `internal` (the brief only lists `DeadlineExceeded`).
- `event` `any` fields with `omitempty` drop only nil, not empty slices.

**Task 2**
- An empty Config saves `null` fields. Adding `omitempty` would change the plan-mandated tags.
- `Dir()` does not tighten an existing looser `~/.spar`, but the global constraint says 0700. The final review should decide.
- No directory fsync after rename.

**Task 3**
- Folder expansion skips symlinked kubeconfigs (ConfigMap mounts). Consider `os.Stat` on symlinks.
- `os.IsNotExist` is used instead of `errors.Is(fs.ErrNotExist)` on the wrapped `LoadFromFile` error.
- `RESTConfigFor` returns a raw error. Map it to `apierr` where it is surfaced.

**Task 4**
- The retry timer select can fire after stop or after Reload re-adds the context (`manager.go:346-352`).
- Dial uses the caller's context, so a caller cancel leads to unreachable and a retry. Derive it from `m.ctx`.
- The hang test asserts only the error code, not the listed state or the absence of late events.
- The hang test sleeps 5s, not the 30s in the brief (implementer deviation, accepted by the re-reviewer).

**Task 5**
- A 150ms sleep stands in for watcher readiness. There is no readiness signal.
- Symlink targets edited in place are not seen. A deleted and recreated directory source is not re-watched.
- There is no catch-up Reload after the watches are registered, so changes between `NewManager` and `Watch` are missed.
- The fix commit subject lost a word ("no reload watch cancel"). Cosmetic.
- `TestWatcherNoReloadAfterCancel` exercises the guard only probabilistically.

**Task 6**
- Category ignores group, so a CRD named like a builtin is misfiled if the CRD list is incomplete.
- `TestDiscoverMarksCRDsAndSorts` indexes without a length check. **Carried to Task 7 (done).**
- `Columns` and `Verbs` serialize as JSON `null` when nil. **Carried to Task 7 (done).**
- Sort ties on Kind are not broken by group and version. **Carried to Task 7 (done).**
- There was no separate failing-test step (process).

**Task 7**
- `events.k8s.io` Event has no columns.
- The `Discover` loop variable `d` shadows the `discovery` parameter.
- `Discover` compiles CRD JSONPaths on every discovery. **Carry to Task 11/16:** the row path must cache `ColumnsFor` per type.
- `ColumnsFor` returns the shared builtin slice. Copy it or document it as read-only.
- `Init:ExitCode:` and `Init:Signal:` classify as pending, arguably error.
- float64 printer values render as `1e+06`. Use `FormatFloat`.

**Task 8**
- A stale `lastErr` can report forbidden on timeout after an RBAC grant. Clear it on sync.
- Shutdown during a wait with a recorded error returns that error instead of `internal` "cache shut down".
- `Acquire` can return a handle on an informer that Shutdown stopped between unlock and wait.
- Handlers are not removed on `Handle.Release`. **Carry to Task 11:** the hub must call `remove()` before `Release` on unsubscribe.
- `m.conns` is called under the cache lock. **Carry to Task 16:** check lock order with the cluster manager.
- The grace tests use a 20ms real sleep.

**Task 9**
- Minors only. The reviewer output was partly garbled, and no individual items were recorded in the ledger.

**Task 10**
- `BuildRow` conversion failure gives an empty Key. **Carry to Task 11:** the hub must skip rows with an empty Key.
- On overflow the hub must discard the batch and send a resync built from the store after Flush. **Carry to Task 11:** the UI must treat resync as replace (Task 19).
- `NewCoalescer(limit<=0)` overflows immediately. Clamp or document it.
- No tests for Remove then Update, Update then Add, or drop after overflow.

**Task 11**
- Review pending. No findings recorded yet.

**Task 12**
- The chmod-on-existing-file path is untested.
- The concurrency test entries are identical. Use the index in Name.
- `NewFileLogger` does not create the parent directory. **Carry to Task 16:** the core must call `config.Dir()` first and surface audit write errors.

## 6. How to run it

```
cd ~/open-source-project/spar-phase1 && make test && make lint
```
