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

1. Fix the flaky tests (`ClusterOverview` GPU inventory, `TestUnauthorizedWatchErrorMarksAuthExpiredAndStopsInformers`, `ops.TestLogsFlushOnInterval`) and the two test waits without a timeout.
2. Log download through a Go `SaveFileDialog` binding (Blob download is unverified in WKWebView).
3. Final whole-branch review, then the spec §11.1 acceptance walkthrough against real clusters, including the live checks never run for Tasks 18, 21, 22, 26, 29, 32 and 33.
4. Docs drift: README method count (32), `cmd/spar-server` listed but absent, stale "not written yet" text in `phase-1.md`, xterm.js listed as a later phase.

## Phase B: production engineering (macOS)

| Area | Plan |
|---|---|
| Release | Tag-triggered workflow: `wails build -platform darwin/universal`, codesign with hardened runtime and entitlements, notarize and staple, SBOM (syft), checksums signed with cosign, GitHub Release. Needs an Apple Developer ID. |
| Versioning | Semver tags; version injected with `-ldflags` and `wails.json` `info.productVersion`; shown in About, `Debug()` and audit entries; CHANGELOG. |
| Diagnostics | Rotating local log in `~/.spar/logs` (0600), "Open logs folder" action, local crash dump. No telemetry. |
| Config | `version:` key with migrations; warn on unknown keys. |
| CI security | govulncheck, `npm audit --omit=dev --audit-level=high`, CodeQL (Go, JS), Dependabot (gomod, npm, actions), actions pinned by SHA, `npm run lint` (oxlint). |
| Updates | Opt-in update check against signed release metadata; full auto-update in Phase 6. |
| Legal | Decide spec Q4 (licence, name check); LICENSE, generated third-party NOTICE, SECURITY.md. |
| Docs | User guide, troubleshooting, security model and trust boundaries. |

## Phase C: product scope (spec phases 2-6)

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
