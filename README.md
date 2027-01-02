<p align="center"><img src="docs/brand/spar-logo.svg" alt="Spar" width="240"></p>

<p align="center"><b>A Kubernetes IDE for the desktop: fast, keyboard-first, GPU-aware, with AI diagnosis that never writes to your cluster.</b></p>

<p align="center">
  <a href="https://github.com/SeptBlast/spar/releases/latest">Download</a> ·
  <a href="docs/user-guide.md">User guide</a> ·
  <a href="docs/troubleshooting.md">Troubleshooting</a> ·
  <a href="docs/security-model.md">Security model</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

---

Spar is a desktop application for working with Kubernetes clusters. It reads your existing kubeconfig files, connects only when you ask it to, and keeps a live, server-side cache of the resources you are viewing, so large clusters stay responsive. It is free, needs no account and sends no telemetry.

## Install

Spar runs on macOS 13 (Ventura) or later, on Apple silicon and Intel.

**Homebrew**

```sh
brew trust septblast/tap
brew install --cask septblast/tap/spar
```

Recent Homebrew versions install casks only from taps you have trusted; the first command does that once. Update with `brew upgrade --cask spar`.

**Direct download**

Download `Spar-<version>-universal.dmg` from [Releases](https://github.com/SeptBlast/spar/releases). Every release is signed with a Developer ID, notarized by Apple, and published with `SHA256SUMS`, a Sigstore signature of that file, and an SPDX software bill of materials.

## Features

**Clusters and navigation**
- Every context from your kubeconfig files and folders, reloaded when they change, including exec and SSO credential plugins.
- A cluster catalog grouped by source, with EKS, GKE and AKS detection, a stable colour per cluster, and a pinned hotbar.
- Discovery of clusters in your AKS, EKS and GKE accounts, using your own cloud CLIs and credentials.
- A navigation tree built from each cluster's API discovery, including Device Resources (DRA), Gateway API and custom resources.
- Several clusters open at once, in up to four split panes, with side-by-side comparison and cross-cluster YAML diff.

**Resources**
- Live tables for any resource or CRD, with the CRD's own printer columns, filters, and virtualised rendering for tens of thousands of rows.
- A Pod view with container status, QoS, owner and node links, and current CPU and memory usage.
- Detail panels with YAML editing, conflict detection on concurrent changes, and schema validation.
- Production and read-only cluster tags, enforced in the backend, and an audit log of every change.

**Operations**
- Log streaming across many pods, interactive shells, debug containers and node shells.
- Port-forwarding that survives pod restarts, scaling, rollouts, cordon and drain with an eviction preview.
- Helm releases: install, upgrade with a values diff, and rollback.
- Argo CD and Flux views, and a Security Center with built-in posture checks and Trivy Operator reports.

**GPUs and metrics**
- Accelerator family and product on every node, GPU columns, and a cluster-wide GPU inventory.
- Charts from Prometheus or Mimir for pods, containers and nodes, including NVIDIA DCGM utilisation, memory, temperature, power and XID errors.
- A Cost view priced per cluster from your own rates.

**AI assistance** (optional, off until you add a provider)
- **Diagnose** an object, **Explain** a YAML field from its schema, and **Ask** questions across clusters.
- Works with Claude, any OpenAI-compatible endpoint, or a local model through Ollama.
- The model has read-only tools only. A suggested fix is shown as a diff and applied only by you, through the same confirmations and audit as a manual edit.
- Secrets are redacted before anything leaves your machine, you can preview exactly what will be sent, and each cluster has its own AI policy (off by default on production clusters).

## How Spar compares

| | Lens | k9s | Spar |
|---|---|---|---|
| Interface | Desktop | Terminal | Desktop |
| Free, without an account | Core only | Yes | Yes |
| Resource cache | In the UI | In the client | In the Go backend, with pushed row diffs |
| Columns for any CRD | Limited | Partial | From `additionalPrinterColumns` |
| GPU inventory and DCGM metrics | No | No | Yes |
| Several clusters side by side | Limited | No | Yes |
| Cloud discovery, GitOps, security views | Paid tiers | No | Included |
| AI diagnosis | Paid add-on | No | Included, with a local-only option |

## Principles

- **Kubernetes RBAC is the authority.** Spar never grants more than the cluster does.
- **No contact without your action.** Spar connects to a cluster, and runs credential plugins, only when you open, expand or connect it ([ADR 0008](docs/adr/0008-no-implicit-cluster-contact.md)).
- **AI reads; people write.** Models never receive a tool that changes a cluster.
- **Secrets stay local.** Secret values are never cached or sent to a model, and API keys live in the macOS Keychain.
- **No accounts, telemetry or paywall.**
- **Clean-room implementation.** No Lens code is copied, decompiled or patched.

## Configuration

Spar stores its settings in `~/.spar/config.yaml`, or in `$SPAR_HOME/config.yaml` when that variable is set. Most options are also available in **Settings**. The directory is created with mode `0700` and the file is written atomically with mode `0600`.

```yaml
kubeconfigs:                 # empty means $KUBECONFIG, else ~/.kube/config
  - ~/.kube/config
  - ~/.kube/configs/         # a folder loads every file in it
clusters:                    # keyed by cluster ID (the context name)
  prod-01:
    production: true         # red frame, typed-name delete, AI off by default
    color: "#0f766e"         # optional avatar colour
  staging:
    readOnly: true           # every change is refused in the backend
    aiPolicy: local-only     # off | local-only | any
hotbar:
  - prod-01
```

Loosening a guard, adding a kubeconfig source or credential plugin, and scaling a production workload to zero all ask for confirmation in a native dialog. The audit log is `~/.spar/audit.jsonl`; it rotates at 10 MiB and keeps five files. If the configuration cannot be parsed, Spar keeps a copy, starts with safe defaults and shows a warning.

Metrics sources, AI providers and prices are covered in the [user guide](docs/user-guide.md).

## Architecture

```
React UI ── Wails bindings and events ── core.API (Go)
                                          ├─ cluster     kubeconfig sources, health, connection on request
                                          ├─ cache       dynamic informers, reference-counted
                                          ├─ stream      filtered rows pushed as batched diffs
                                          ├─ resources   discovery, columns, accelerators, status
                                          ├─ ops · forward · helm   logs, exec, port-forward, releases
                                          ├─ metrics · security · cloud
                                          ├─ ai          providers, redaction, read-only tools
                                          └─ audit · config
```

The backend owns the cache and sends the UI precomputed rows, which keeps the interface responsive without holding whole clusters in browser memory. The desktop app opens no listening port and loads only bundled assets under a strict content security policy.

More detail: [high-level design](docs/architecture/HLD.md) ([interactive](docs/architecture/hld.html)), [design specification](docs/superpowers/specs/2026-10-19-spar-design.md) and [architecture decisions](docs/adr/).

## Roadmap

Phases 1 to 4 (core desktop, operations, metrics and AI) are complete, and version 0.1.0 is the first public release. Next on the roadmap:

- **Server mode:** one shared deployment for a team, with OIDC sign-in and every action run under the user's own Kubernetes RBAC through impersonation ([design](docs/superpowers/specs/2026-10-19-spar-design.md), section 8).
- **Linux and Windows** desktop builds.

## Development

Requirements: Go 1.27, Node 26, the Wails CLI v2.17.4 (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.4`), Xcode Command Line Tools, and `golangci-lint`. End-to-end tests also need Docker or Colima, kind and kubectl.

| Command | Purpose |
|---|---|
| `make dev` | Run the desktop app with hot reload |
| `make build` | Build `cmd/spar/build/bin/Spar.app` |
| `make lint` · `make test` · `make spell` | Lint, unit tests and spelling |
| `make test-envtest` | Integration tests against a real kube-apiserver |
| `make test-e2e` | End-to-end tests against a kind cluster |
| `npm --prefix web run lint` · `npm --prefix web test` | UI lint and tests |

Set `SPAR_HOME` to a scratch directory to run a development build against a test kubeconfig without touching your own settings.

Contribution guidelines, the CI pipeline and the release process are described in [CONTRIBUTING.md](CONTRIBUTING.md).

## Repository layout

```
cmd/spar/              desktop application (Wails v2)
internal/              Go packages behind core.API
web/                   React and TypeScript UI
test/envtest/          integration tests and benchmarks against a real kube-apiserver
test/e2e/              end-to-end tests against kind
test/live/             read-only measurements against a real cluster
packaging/homebrew/    Homebrew cask template
scripts/               release, signing, notarization and maintenance scripts
docs/                  user documentation, design, decisions and progress records
```

## Security

Please report vulnerabilities privately as described in [SECURITY.md](SECURITY.md). The [security model](docs/security-model.md) describes what Spar stores, what it sends, and how it protects your clusters.

## License

Copyright 2026 SeptBlast. Licensed under the [Apache License, Version 2.0](LICENSE); see [NOTICE](NOTICE).
