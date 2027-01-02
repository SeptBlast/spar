<p align="center"><img src="docs/brand/spar-logo.svg" alt="Spar" width="240"></p>

# Spar

**A modern Kubernetes IDE.** Everything you use Lens for, built from scratch: a fast Go backend, a keyboard-first React UI, built-in AI diagnosis with no paywall, and one codebase that runs as a desktop app or as a shared team server.

> **Status:** Phase 1 (core desktop) is code-complete on `main`: all 33 plan tasks are done. Working today: the Go backend, the Wails desktop shell, the catalog tree and hotbar, per-cluster navigation, live tables for any resource, the Pod table with container status and metrics-server usage, rich Pod detail, GPU-first node display and cluster GPU inventory, YAML editing with conflict handling, the logs and shell dock, resizable panels, the ⌘K palette and keyboard map, saved layout, themes and text size, in-app settings and safe kubeconfig editing, split panes with cross-cluster compare and diff, and kind e2e tests with CI. Remaining: the final whole-branch review and the acceptance walkthrough against real clusters. See the [build log](docs/progress/phase-1.md), the [HLD](docs/architecture/HLD.md) and the [design spec](docs/superpowers/specs/2026-10-19-spar-design.md).

---

## Install

macOS 13 (Ventura) or later, Apple silicon or Intel:

```sh
brew install --cask septblast/tap/spar
```

Or download `Spar-<version>-universal.dmg` from [Releases](https://github.com/SeptBlast/spar/releases). Every release is signed with a Developer ID and notarized by Apple, and lists its SHA-256 in `SHA256SUMS`. Update with `brew upgrade --cask spar`.

## Documentation

- [User guide](docs/user-guide.md)
- [Troubleshooting](docs/troubleshooting.md)
- [Security model](docs/security-model.md)

## Why Spar

| | Lens | k9s | **Spar** |
|---|---|---|---|
| GUI | ✅ | ❌ (TUI) | ✅ |
| Free, no account | ❌ (key features paywalled) | ✅ | ✅ |
| Scales to 10k+ objects | ⚠️ (cache lives in the browser) | ✅ | ✅ (Go informer cache) |
| Any CRD gets real columns | ❌ | ⚠️ | ✅ (`additionalPrinterColumns`) |
| GPU-first (accelerator family, GPU inventory) | ❌ | ❌ | ✅ |
| Several live clusters side by side | ⚠️ | ❌ | ✅ |
| Multi-pod log streams | ❌ | ⚠️ | ✅ |
| GPU metrics (DCGM) | ❌ | ❌ | ✅ |
| Hotbar, cloud cluster import, GitOps, Security Center | 💲 | ❌ | ✅ never paywalled |
| AI diagnosis | 💲 AI Premium | ❌ | ✅ any provider, local-only option |
| Shared team server with SSO | ❌ | ❌ | ✅ (Kubernetes RBAC via impersonation) |

The name: a *spar* is a ship's mast or boom, the part that holds the sails, steered by the helmsman (*kubernetes*, κυβερνήτης).

## Features (by phase)

Phases follow spec §11. ✅ = working on the branch, 🚧 = in progress, the rest is planned.

1. **Core desktop**
   - ✅ Every kubeconfig context, files and folders, live reload on change; EKS / exec-auth and auth-provider (SSO) contexts.
   - ✅ Health states per cluster; connects **only when you ask** (click, expand, hotbar, Connect); expired credentials stop that cluster and wait for you.
   - ✅ **Cluster catalog:** tree grouped by kubeconfig source, EKS/GKE/AKS detection with in-house glyphs, a stable colour per cluster, production ring and read-only lock, a pinned **hotbar** (drag or Alt+←/→, ⌥⌘1–9).
   - ✅ **Navigation tree** per cluster, driven by discovery: Overview, Applications (grouped by `part-of` / `name`), Nodes, Workloads, Config, Network (with Ingress and Gateway API subfolders), Storage, **Device Resources (DRA)**, Namespaces, Events, Access Control, Custom Resources.
   - ✅ Live tables for any resource or CRD (with `additionalPrinterColumns`), namespace / label / search filters, virtualised for 10k+ rows; gzip-LIST cold sync (5.7k pods in about 4 s on a remote cluster).
   - ✅ **Pod table:** container status circles (init first), QoS, Controlled By / Node / Namespace links with back/forward, warnings, metrics-server CPU and Memory.
   - ✅ Detail panel (Overview, YAML, Events), YAML editor with conflict detection, guarded delete, Secret reveal on confirm.
   - ✅ **Rich Pod detail:** properties, volumes, init and main containers with probes, ports and env, actions.
   - ✅ Production and read-only cluster tags enforced in the backend; audit log of every mutation and shell.
   - **GPU-first:** ✅ accelerator family and product on Node rows, GPU columns, GPU inventory API, accelerator icon and family filter chips, Resources cards, cluster GPU overview.
   - ✅ Logs and shell dock (log viewer with search and download, xterm.js shells).
   - ✅ ⌘K palette, keyboard map, saved layout, Light/Dark/System themes, text size, debug panel.
   - ✅ Resizable columns, detail panel and dock; in-app settings and safe kubeconfig editing (validated, last 5 timestamped `.bak.*` copies kept).
   - **Multiple live contexts:** ✅ several clusters live at once, up to 4 split panes, compare merged or side by side, cross-cluster YAML diff.
2. **Ops:** multi-pod logs, port-forward with auto-reconnect, scale/rollout/CronJob actions, cordon/drain with an eviction preview, node shell, debug containers, Helm releases (values diff, rollback, install), **cloud account discovery** (AKS/EKS/GKE with your own credentials), **GitOps** (Argo CD and Flux views with guarded actions), **Security Center** (built-in posture checks, Trivy Operator reports).
3. **Metrics:** Prometheus / Mimir (with tenant header), NVIDIA DCGM GPU metrics, pod/container/node charts, Cost view. Basic metrics-server usage already ships in Phase 1.
4. **AI:** Diagnose, Explain, Ask (read-only agent over your clusters), suggested fixes as reviewable diffs. Supports Claude, any OpenAI-compatible endpoint and Ollama. Secrets are redacted, with an AI policy per cluster.
5. **Server mode:** OIDC (Keycloak) or trusted-proxy auth, per-user Kubernetes RBAC through impersonation, clusters from Vault, Helm chart.
6. **Polish:** cross-cluster saved views, extension API, signed releases, auto-update.

## Architecture at a glance

```
React UI ── transport (Wails events | WebSocket, Phase 5) ── core.API (Go, 91 methods)
                                                               ├─ cluster    kubeconfig, health, connect on user action only
                                                               ├─ cache      dynamic informers, ref-counted, gzip LIST sync
                                                               ├─ stream     filter → rows → 150 ms diff batches
                                                               ├─ resources  discovery, columns, accelerators, pod status
                                                               ├─ ops        logs, exec
                                                               ├─ forward    port-forwards, saved forwards
                                                               ├─ audit · config
                                                               └─ helm · metrics · ai (Phases 2–4)
```

- The **backend owns the cache** (k9s-style dynamic informers). The **UI receives pushed diffs** of precomputed rows (Lens-style responsiveness without the browser memory cost).
- **Desktop mode has no listening port.** The UI talks to Go through Wails bindings, and loads only bundled assets under a CSP that allows no inline or remote scripts.
- **Server mode** uses the same `core.API` over WebSocket. Every user action runs with that user's own Kubernetes RBAC.

Details: [HLD](docs/architecture/HLD.md) ([interactive version](docs/architecture/hld.html)) · [design spec](docs/superpowers/specs/2026-10-19-spar-design.md) · [architecture decisions](docs/adr/)

## Repository layout

```
cmd/spar/                 desktop app (Wails v2)
internal/                 apierr, audit, buildinfo, cache, cluster, config, core, event, ops, resources, stream, transport/wails
                          (cmd/spar-server, helm, metrics, ai, transport/ws arrive in later phases)
packaging/homebrew/       Homebrew cask template (rendered by the release workflow)
scripts/                  release build, signing and notarization, secrets wizard, third-party notices
web/                      React + TypeScript UI (embedded into the desktop binary from web/dist)
test/envtest/             integration tests and the 10k-pod benchmark against a real kube-apiserver
test/live/                read-only measurements against a real cluster (build tag "live")
docs/                     spec, plan, HLD, ADRs, build log
```

## Tech stack

Go · client-go (dynamic informers, remotecommand) · Wails v2 · React 19 · TypeScript · Vite · TanStack Table/Virtual · Monaco · xterm.js · zustand · Tailwind + shadcn/ui. Later phases: Helm v3 SDK, client-go portforward, uPlot.

## Configuration

`~/.spar/config.yaml` (or `$SPAR_HOME/config.yaml`). Spar creates the directory with mode `0700` and writes the file atomically with mode `0600`.

```yaml
kubeconfigs:                  # empty: KUBECONFIG, else ~/.kube/config
  - ~/.kube/config
  - ~/.kube/configs/          # folder: every file is loaded
clusters:                     # keyed by cluster ID: the context name (name@file if two sources repeat it)
  prod-01:
    production: true          # red ring + type-the-name to delete
    color: "#0f766e"          # optional: override the derived avatar colour (any CSS colour)
  prod-uat-aws-k8s-cluster:
    readOnly: true            # Apply, Delete and Shell are refused in the backend
hotbar:                       # pinned clusters, in display order
  - prod-01
  - prod-uat-aws-k8s-cluster
```

The hotbar and tags are also set from the UI (pin, drag to reorder). Tags stay with the kubeconfig file and context they were set on: Spar records `file` and `context` in each `clusters:` entry, so a same-named context in another file never inherits them. Clearing `readOnly` or `production`, adding a kubeconfig source, adding a credential plugin (`exec` or `auth-provider`) and scaling a production workload to zero ask for confirmation in a native dialog.

The audit log is `~/.spar/audit.jsonl`. It rotates at 10 MiB and keeps five old files. If `config.yaml` cannot be parsed, Spar keeps a copy as `config.yaml.invalid-*`, starts with defaults and shows a warning, because tags are not applied until the file is fixed.

Planned keys, not read yet: per-cluster `aiPolicy` (`off | local-only | any`) and `prometheus` (`url`, `orgID`) and a top-level `ai.providers` list (Phases 3–4). AI API keys will be stored in the OS keychain, never in this file.

## Principles

- **Clean room.** No Lens code is copied, decompiled or patched. Open-source code is reused only as its licence allows.
- **Kubernetes RBAC is the authority.** Spar never grants more than the cluster does.
- **Never contacts a cluster without your action.** Spar connects, and runs exec or SSO credential plugins, only when you click, expand, use the hotbar or press Connect. Contexts with credential plugins are never retried in the background, and expired credentials stop that cluster until you reconnect ([ADR 0008](docs/adr/0008-no-implicit-cluster-contact.md)).
- **AI reads, humans write.** The model gets read-only tools. Every change it proposes is a diff that you apply.
- **Secrets stay put.** Secret values are never cached or sent to AI. Redaction runs before anything leaves the process.
- **No accounts, no telemetry, no paywall.**

## Development

### Prerequisites

- **Go 1.27** (see `go.mod`).
- **Node 26** and npm (the web app uses `npm ci`).
- **Wails CLI v2.17.0:**
  ```sh
  go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.0
  ```
  The Makefile finds `wails` on `PATH`, else in `$(go env GOPATH)/bin`.
- **macOS:** Xcode Command Line Tools (`xcode-select --install`).
- **Linux:** `sudo apt-get install libgtk-3-dev libwebkit2gtk-4.1-dev`, and build with `-tags webkit2_41`.
- `golangci-lint` for `make lint`.
- For end-to-end tests: Docker (or Colima), [kind](https://kind.sigs.k8s.io/), `kubectl`, and Playwright's Chromium (`npx --prefix web playwright install chromium`).

### Commands

| Command | What it does |
|---|---|
| `make dev` | Runs the desktop app with hot reload (`wails dev` in `cmd/spar`; Wails runs `npm ci` and the Vite dev server for `web/`). |
| `make build` | Builds the desktop app; on macOS the bundle is `cmd/spar/build/bin/Spar.app`. |
| `make test` | Go unit tests: `go test ./internal/...`. |
| `make lint` | `golangci-lint run ./...`. |
| `make test-envtest` | Integration tests against a real kube-apiserver and etcd (envtest, Kubernetes 1.37; assets fetched by a pinned `setup-envtest`). |
| `make perf` | 10k-pod benchmark (envtest, tags `envtest perf`): cold and warm snapshot time and heap. |
| `make test-e2e` | Go end-to-end tests against kind: log following, exec, bash to sh fallback. |
| `npm --prefix web test` | Frontend unit tests (Vitest and Testing Library). |
| `(cd web && npx playwright test)` | UI smoke test of the real app through `wails dev` against kind. |
| `make web` | Builds only the frontend into `web/dist`. |

`SPAR_HOME=/some/dir` points Spar at a scratch config and audit log, which is handy for `make dev` against a test kubeconfig.

### End-to-end tests

```sh
kind create cluster --config test/e2e/kind.yaml   # cluster "spar-e2e", context kind-spar-e2e
make test-e2e
(cd web && npx playwright test)                    # starts wails dev with only the kind cluster
kind delete cluster --name spar-e2e
```

`kind create cluster` switches your kubectl current-context to `kind-spar-e2e`; switch back with `kubectl config use-context <yours>`. The Playwright run uses a temporary `SPAR_HOME` whose only kubeconfig source is the kind cluster, so it never sees your other clusters or `~/.spar`.

### Continuous integration

One workflow, `.github/workflows/ci.yml`, runs everything in three stages:

1. **Checks**, in parallel:
   - **title:** pull-request title format (pull requests only).
   - **go:** golangci-lint (pinned v2.15.0, the same checks as `make lint`; the stricter linters report only code new since `origin/main`, `make lint-all` shows the rest), codespell, `go test -race ./internal/...` with coverage, `make test-envtest`.
   - **web:** `npm ci`, `npm run lint` (oxlint), `npm run test:coverage`, `npm run build`.
   - **govulncheck**, **npm-audit** (production dependencies) and **licences** (dependency licence allow-list).
   - **codeql** (Go, JS/TS), while the repository is public.
2. **Integrate**, after go and web:
   - **e2e:** a kind cluster, `make test-e2e`, then the Playwright smoke test under `xvfb` on Linux.
   - **build:** `wails build` on macOS, with the app uploaded as an artifact.
   - **sonar:** SonarQube Cloud, using the Go and web coverage from stage 1.
3. **Release**, for a `vX.Y.Z` tag only (see [Releasing](#releasing-macos)).

| Event | Runs |
|---|---|
| Pull request | stages 1 and 2 |
| Push to `main` | stages 1 and 2, without title |
| Tag `vX.Y.Z` | go, web, e2e, govulncheck, npm-audit, licences, then release; a failing check stops the release |
| Weekly (Mondays) | govulncheck, npm-audit, codeql |
| Manual run | stages 1 and 2; with `release_version` set, also an unsigned release DMG |

Editing a pull-request title does not re-run the pipeline. Re-run the title job after fixing a title.

CodeRabbit reviews pull requests (`.coderabbit.yaml`, advisory). Dependabot (`.github/dependabot.yml`) groups weekly Go, npm and Actions updates; all actions are pinned to commit SHAs. See [CONTRIBUTING.md](CONTRIBUTING.md).

### Live measurements (read-only)

`test/live` measures cold sync against a real cluster. It is behind the `live` build tag and skips unless `SPAR_LIVE_CONTEXT` names a kubeconfig context:

```sh
SPAR_LIVE_CONTEXT=my-context go test -tags live -count=1 -v -run ColdSync ./test/live/
```

It only issues GET, LIST and WATCH requests, plus the SelfSubjectAccessReviews that Spar's normal subscribe path creates.

### Releasing (macOS)

A tag `vX.Y.Z` on `main` runs the release stage of `.github/workflows/ci.yml` on a macOS runner, once the checks pass:

1. `scripts/release/macos.sh` builds the universal app with the version linked in, bundles `LICENSE`, `NOTICE` and `THIRD_PARTY_NOTICES.txt`, signs it with the Developer ID and the hardened runtime, notarizes and staples the app, then builds, signs, notarizes and staples the DMG.
2. The workflow publishes a GitHub Release with the DMG, `SHA256SUMS`, an SPDX SBOM and the third-party notices. Tags with a suffix (`v0.2.0-rc.1`) become pre-releases.
3. For final releases it renders `packaging/homebrew/spar.rb.tmpl` and pushes `Casks/spar.rb` to `<owner>/homebrew-tap`, where `<owner>` is the account that holds this repository.

One-time setup: `scripts/release/setup-secrets.sh` walks you through the Developer ID certificate and the App Store Connect API key for notarization, creates the deploy key that lets releases push to the tap, and stores them as GitHub secrets. `make release-dry` (or a manual run of the CI workflow with `release_version` set) builds the same DMG unsigned. Add user-visible changes to `CHANGELOG.md`.

### Preview app (local only)

`.superpowers/refresh-preview.sh` rebuilds a separate "Spar Preview" app from a pushed branch in a separate worktree (`../spar-preview`), copies it to `~/Applications/Spar Preview.app` and opens it. It is a local maintainer script: `.superpowers/` is gitignored, so the script is not in the repository.

## License

Copyright 2026 SeptBlast. Licensed under the [Apache License, Version 2.0](LICENSE); see [NOTICE](NOTICE). Report vulnerabilities as described in [SECURITY.md](SECURITY.md).
