# Spar production-readiness plan

- Created: 2026-12-28, after Phase 1 was merged to `main` (`ad1013e`).
- Scope decision (owner): **macOS only** for v1. Linux and Windows builds stay out of CI and releases.
- Inputs: a backend security review, a frontend/webview security review, a spec-versus-code gap analysis, `govulncheck ./...` and `npm audit --omit=dev`.

## Phase 0: security cleanup

| # | Sev | Finding | Fix | Status |
|---|---|---|---|---|
| S1 | High | Tags (`readOnly`, `production`) are keyed by the context ID, which depends on load order (`name` or `name@file`, `cluster/kubeconfig.go` `uniqueID`). A same-named context in an earlier source takes the tags; the real cluster loses them. `RenameContext` drops tags. | Bind tags to the context's file and name; migrate on rename; never move tags to another context. | done |
| S2 | High | `cluster.Manager.reload` drops replaced or removed entries with `dropLocked` and runs no disconnect hooks. Old informers and subscriptions keep running; `cache.Acquire` reuses an entry built on an old connection, so a table can show one cluster while Apply/Delete hit another. | Run the disconnect hooks for replaced and removed entries; rebuild cache entries whose connection is stale. | done |
| S3 | High | `golang.org/x/net` v0.57.0 (6 reachable vulns), `dompurify` 3.4.17 through `monaco-editor`. | x/net v0.64.0 (v0.60 fixed six, v0.64 fixes GO-2026-7051); monaco-editor 0.58.0; `overrides.dompurify` ^3.5.2. | done |
| S4 | Medium | Bound methods trust the webview: any absolute folder can become a source and any file in it can be read or written; clearing `readOnly`/`production` and adding `exec` credential plugins need no confirmation. | Read and write only files that parse as a kubeconfig; native confirmation (outside the webview) for clearing guard tags, adding sources and adding/changing `exec` or `auth-provider` users. | done |
| S5 | Medium | Audit gaps (secret reveal, tags, settings, connect, logs; exec without container and command), raw parser errors in entries, no rotation. | Add the verbs and fields, sanitize errors, rotate by size at 0600. | done |
| S6 | Medium | No production guard on Apply (scale to 0); open shells survive a read-only tag, disconnect or reload. | Native confirmation for production scale-to-zero; close the cluster's exec sessions on those events. | done |
| S7 | Medium | Unbounded log batches (~1 GB), one IPC event per exec write, no session or subscription caps. | Byte budgets per event and per line, coalesced exec output, count caps. | done |
| S8 | Medium | Bound calls have no timeout; `SubscribeObject` skips the access check and waits forever on a forbidden list. | Per-call timeouts; access check or single GET in `SubscribeObject`; stop waiting on 403. | done |
| S9 | Low | Production CSP blocks the inline theme script; CSP lacks `base-uri`/`object-src`/`form-action`; dropping a file navigates the webview; xterm opens pod-printed links with its default handler. | Bundle the theme script, tighten CSP, disable webview drop, Spar link handler (http/https only, confirm). | done |
| S10 | Low | Existing `~/.spar` not tightened to 0700; symlink race in kubeconfig writes; single `.bak`; `crypto/rand` failure panics; malformed `config.yaml` makes the app unusable. | chmod on start; re-check after resolving; timestamped backups; return an error; fall back to defaults with a visible error. | done |

## Phase A: finish Phase 1

| # | Item | Status |
|---|---|---|
| A1 | Flaky tests and unbounded test waits | done: the core auth-expiry test raced the hub's drop order and a watch registered after `trip()` (fixed, 200/200 under stress); the ops and overview flakes were already fixed by `3b7d021` and `009ec60` (4000/4000 and 50/50 runs); waits in `cache/manager_test.go` and `core/authexpiry_test.go` are bounded |
| A2 | Log download | done: native save dialog through the transport-only `SaveTextFile` binding (0600, atomic, 256 MiB cap) |
| A3 | Final whole-codebase review | done: 1 Critical, 13 Important and 12 Minor findings. All Critical and Important ones are fixed, and so are M1-M11, plus Failed-pod status and sidecar restarts. M12 (YAML schema validation, warning events in Overview and in the pod ⚠ marker) moves to Phase 2. |
| A4 | Acceptance gaps in automated tests | done: every mutating `core.API` method on a read-only cluster, 3 independent panes, the Deployment diff, System theme following the OS |
| A5 | §11.1 acceptance walkthrough | ready for the owner: `docs/progress/phase-1-acceptance.md` lists the automated evidence and the live steps; run them on a built app launched from Finder |
| A6 | Docs drift | done: README, `phase-1.md` and the HLD (`HLD.md`, `hld.html`) match the code |

Review fixes that change behaviour:

- **Credential plugins from Finder (C1):** the app merges the login shell's `PATH` (`internal/shellenv`), so `aws`, `kubelogin` and `gke-gcloud-auth-plugin` are found when Spar is not started from a terminal.
- **Disconnect (I1):** Disconnect wins over a connect in flight; nothing reconnects after it.
- **Guard tags on kubeconfig edits (I2):** renaming a guarded context in the editor, or adding a new route to a guarded server, asks in a native dialog and carries the guard to the new context before the file is written.
- **Expired credentials (I3):** direct API calls that hit an expired credential mark the cluster `auth_expired`, and polling stops until you reconnect.
- **Unreachable clusters (I4):** a cluster whose watches keep failing moves to Unreachable. Its panes and Overview keep the cached data under an "Unreachable since …" banner.
- **Pod status (I5):** native sidecars no longer show `Init:x/y`. Container creation and image errors, unknown waiting reasons and Failed pods are no longer green.
- **Merged compare (I6):** selection, metrics and bulk-delete guards work per cluster, and clusters that are not connected show a Connect card.
- **Unsaved YAML (I7):** asks before discarding unsaved YAML edits, and saving or a reload never overwrites typing.
- **Rate limits and details (I8, I9):** QPS 50 / burst 100; access reviews cached for 60 s; detail subscriptions debounced and reusing the cluster-wide informer; bulk delete 4 at a time.
- **Terminal output (I10):** multi-byte characters are no longer split at chunk edges.
- **Kubeconfig paths (I11):** relative certificate and token paths work, and `$KUBECONFIG` lists merge like kubectl.
- **Secrets and context actions (I12, I13):** the Secret overview shows its type and key names; Settings has Rename, Namespace and Delete for each context.
- **Minor fixes:** CRD columns come from the listed version; partial discovery expires; a changed kubeconfig user replaces the connection; the kubeconfig watcher restarts after errors; Overview reuses the pod informer; logs default to the last 1000 lines with a Since option.

Known limits: closing the window with unsaved YAML edits does not ask; the Restarts column does not count ordinary init container restarts while a pod initializes (kubectl does).

## Phase B: production engineering (macOS)

| Area | Status |
|---|---|
| Release | done (PR #16): `release.yml` builds the universal app, signs it with the Developer ID and hardened runtime, notarizes and staples, publishes the DMG, `SHA256SUMS`, SPDX SBOM and notices, and bumps the cask. Phase B adds a keyless cosign signature of `SHA256SUMS` (`SHA256SUMS.sigstore.json`); it and build provenance run only while the repository is public. |
| Versioning | done (PR #16): semver tags, version via `-ldflags` (also `buildinfo.Repo` for the update check), About, Debug, audit entries, CHANGELOG. |
| Diagnostics | done: `internal/applog` writes JSON `~/.spar/logs/spar.log` (0700/0600, 10 MiB × 5, secret redaction, klog routed in) and `crash-*.log` via `debug.SetCrashOutput` (newest 10). The app shows a banner after a crash, and Settings > General has Open logs folder. No telemetry. |
| Config | done: `version: 1` with a migration registry on the raw YAML map; a newer file is never rewritten and settings changes are refused; unknown keys warn with suggestions (shown in Settings); `~/` in `kubeconfigs:` works when hand-written. |
| CI security | done: govulncheck and `npm audit --omit=dev --audit-level=high` run on PRs, main and weekly, plus CodeQL (Go, JS/TS, security-extended) when the repository is public. Dependabot, SHA pinning, oxlint and codespell come from the owner's CI work. All CI, security, Sonar, licence, title and release jobs now live in one staged workflow, `.github/workflows/ci.yml`; a tag releases only after its checks pass. |
| Updates | done: opt-in (off by default) GitHub latest-release check at launch and daily, at most hourly, with a per-version dismissible notice. It makes one GET with no auth or cookies, and opens only `https://github.com/` links. Auto-update stays in Phase 6. |
| Legal | done (PR #16): Apache-2.0, NOTICE, third-party notices with a licence allowlist, SECURITY.md. |
| Docs | done: `docs/user-guide.md`, `docs/troubleshooting.md`, `docs/security-model.md`, linked from the README. |

## Phase C: product scope (spec phases 2-6)

Phase 2 (Ops) is planned task by task in `docs/superpowers/plans/2026-12-28-phase-2-ops.md` (tasks C1-C8).

- **Phase 2, Ops:** multi-pod logs, port-forward (127.0.0.1, auto-reconnect), scale/rollout/CronJob actions, cordon and drain with PDB preview, node shell, debug containers, Helm, cloud account discovery, Argo CD and Flux views, Security Center, backend bulk-delete confirmation.
- **Phase 3, Metrics:** Prometheus and Mimir (tenant header), DCGM GPU metrics, uPlot charts, Cost view.
- **Phase 4, AI:** provider interface (Claude, OpenAI-compatible, Ollama) with keychain keys, redaction with golden tests, per-cluster `aiPolicy`, send preview, AI audit entries.
- **Phase 5, Server mode:** `cmd/spar-server`, WebSocket transport, OIDC or trusted proxy, impersonation, SAR-filtered shared cache, Helm chart. Starts only after Phase 0: every S4-S8 issue becomes remote in server mode.
- **Phase 6, Polish:** saved views, extension API (spec Q3), signed releases, auto-update.

## Decisions

- Licence: **Apache-2.0** (2026-12-28). Copyright holder and publisher name: **SeptBlast**. The product name stays **Spar**.
- Distribution: signed and notarized DMG on GitHub Releases plus the Homebrew cask in `homebrew-tap` under the repository owner's account. No Mac App Store (the sandbox cannot run kubeconfig credential plugins).
- Apple Developer account: available; release secrets are set with `scripts/release/setup-secrets.sh`.
- GitHub account: `SeptBlast`. CI takes the owner from `github.repository_owner` and the scripts take the module path from `go list -m`, so neither hard-codes the account.

## Release engineering status

- Done: LICENSE, NOTICE, SECURITY.md, CHANGELOG, generated third-party notices with a licence allowlist, version injection (About, Debug, audit entries), `release.yml` (universal build, Developer ID signing, notarization and stapling, SBOM, GitHub Release, cask bump), `SeptBlast/homebrew-tap` (public), and the secrets wizard.
- Blocked: the repository is private, so release assets are not downloadable by Homebrew or the public until it is made public. Build provenance attestations are also skipped while it is private.

## Open decisions

1. Whether a failed audit write blocks the mutation (fail closed) or only warns.
2. When to make the repository public (needed for the cask and public downloads).
