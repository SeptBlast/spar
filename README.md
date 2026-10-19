# Spar

**A modern Kubernetes IDE.** Everything you use Lens for, built from scratch: a fast Go backend, a keyboard-first React UI, built-in AI diagnosis with no paywall, and one codebase that runs as a desktop app or as a shared team server.

> **Status:** design approved, implementation not started. See the [design spec](docs/superpowers/specs/2026-10-19-spar-design.md).

---

## Why Spar

| | Lens | k9s | **Spar** |
|---|---|---|---|
| GUI | ✅ | ❌ (TUI) | ✅ |
| Free, no account | ❌ (key features paywalled) | ✅ | ✅ |
| Scales to 10k+ objects | ⚠️ (cache lives in the browser) | ✅ | ✅ (Go informer cache) |
| Any CRD gets real columns | ❌ | ⚠️ | ✅ (`additionalPrinterColumns`) |
| Multi-pod log streams | ❌ | ⚠️ | ✅ |
| GPU metrics (DCGM) | ❌ | ❌ | ✅ |
| AI diagnosis | 💲 AI Premium | ❌ | ✅ any provider, local-only option |
| Shared team server with SSO | ❌ | ❌ | ✅ (Kubernetes RBAC via impersonation) |

The name: a *spar* is a ship's mast or boom, the part that holds the sails, steered by the helmsman (*kubernetes*, κυβερνήτης).

## Features (by phase)

1. **Core:** every kubeconfig context (including EKS / exec-auth), live tables for any resource or CRD, filters and search, detail panel, YAML editor with conflict detection, logs, shell, ⌘K palette, production and read-only cluster tags, audit log.
2. **Ops:** multi-pod logs, port-forward with auto-reconnect, scale/rollout/CronJob actions, cordon/drain with an eviction preview, node shell, debug containers, Helm releases, values diff, rollback and install.
3. **Metrics:** metrics-server, Prometheus / Mimir (with tenant header), NVIDIA DCGM GPU metrics.
4. **AI:** Diagnose, Explain, Ask (read-only agent over your clusters), suggested fixes as reviewable diffs. Supports Claude, any OpenAI-compatible endpoint and Ollama. Secrets are redacted, with an AI policy per cluster.
5. **Server mode:** OIDC (Keycloak) or trusted-proxy auth, per-user Kubernetes RBAC through impersonation, clusters from Vault, Helm chart.
6. **Polish:** cross-cluster saved views, extension API, signed releases.

## Architecture at a glance

```
React UI ── transport (Wails events | WebSocket) ── core.API (Go)
                                                      ├─ cluster   kubeconfig, health
                                                      ├─ cache     dynamic informers, ref-counted, lazy
                                                      ├─ stream    filter → rows → 150 ms diff batches
                                                      ├─ ops       logs, exec, port-forward, actions
                                                      ├─ helm · metrics · ai · audit
```

- The **backend owns the cache** (k9s-style dynamic informers). The **UI receives pushed diffs** of precomputed rows (Lens-style responsiveness without the browser memory cost).
- **Desktop mode has no listening port.** The UI talks to Go through Wails bindings.
- **Server mode** uses the same `core.API` over WebSocket. Every user action runs with that user's own Kubernetes RBAC.

Details: [design spec](docs/superpowers/specs/2026-10-19-spar-design.md) · [architecture decisions](docs/adr/)

## Repository layout

```
cmd/spar/            desktop app (Wails)
cmd/spar-server/     server (Phase 5)
internal/            core, cluster, cache, stream, resources, ops, helm, metrics, ai, audit, config, transport
web/                 React + TypeScript UI
docs/                specs and ADRs
test/                envtest integration and kind e2e
```

## Tech stack

Go · client-go (dynamic informers, remotecommand, portforward) · Helm v3 SDK · Wails · React 19 · TypeScript · Vite · TanStack Table/Virtual · Monaco · xterm.js · Tailwind + shadcn/ui · uPlot

## Configuration (planned)

`~/.spar/config.yaml`:

```yaml
kubeconfigs:
  - ~/.kube/config
  - ~/.kube/configs/          # folder: every file is loaded
clusters:
  prod-01:
    production: true          # red accent + type-to-confirm destructive actions
    aiPolicy: local-only      # off | local-only | any
    prometheus:
      url: https://mimir.example/prometheus
      orgID: default
  prod-uat-aws-k8s-cluster:
    readOnly: true
ai:
  providers:
    - name: claude
      type: anthropic
    - name: simplismart
      type: openaicompat
      baseURL: https://<endpoint>/v1
      local: true
    - name: ollama
      type: openaicompat
      baseURL: http://localhost:11434/v1
      local: true
```

API keys are stored in the OS keychain, never in this file.

## Principles

- **Clean room.** No Lens code is copied, decompiled or patched. Open-source code is reused only as its licence allows.
- **Kubernetes RBAC is the authority.** Spar never grants more than the cluster does.
- **AI reads, humans write.** The model gets read-only tools. Every change it proposes is a diff that you apply.
- **Secrets stay put.** Secret values are never cached or sent to AI. Redaction runs before anything leaves the process.
- **No accounts, no telemetry, no paywall.**

## Development

Not yet scaffolded. The Phase 1 implementation plan will define the setup (`go`, `wails`, `pnpm`) and the commands.

## License

Private, all rights reserved, until a public release is decided (spec Q4).
