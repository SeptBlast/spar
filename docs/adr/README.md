# Architecture Decision Records

Short records of decisions that shape Spar. Each one states the context, the decision, and what follows from it. The full design is in [the spec](../superpowers/specs/2026-10-19-spar-design.md).

| # | Decision | Status |
|---|---|---|
| [0001](0001-clean-room-implementation.md) | Clean-room implementation, not a Lens fork | Accepted |
| [0002](0002-go-react-dual-mode.md) | Go + React, one codebase for desktop (Wails) and server | Accepted |
| [0003](0003-backend-informer-cache.md) | Backend-owned dynamic informer cache with pushed row diffs | Accepted |
| [0004](0004-pluggable-ai-read-only-tools.md) | Pluggable AI providers, read-only tools, redaction by default | Accepted |
| [0005](0005-server-mode-impersonation.md) | Server mode authorises through Kubernetes impersonation + SubjectAccessReview | Accepted |
| [0006](0006-gpu-first-and-multi-context.md) | GPU-first display and multiple live contexts are Phase 1 scope | Accepted |
| [0007](0007-catalog-navigation-gitops-security-no-paywall.md) | Cluster catalog, navigation tree, rich Pod detail, GitOps and Security built in (never paywalled) | Accepted |
| [0008](0008-no-implicit-cluster-contact.md) | Spar never contacts a cluster or runs its credential plugin without a user action | Accepted |
| [0009](0009-helm-v4.md) | Helm v4 SDK; Kubernetes libraries held at v0.37 until Helm supports v0.38 | Accepted |
| [0010](0010-metrics-sources.md) | Metrics sources: fixed PromQL, Keychain credentials, https-only direct URLs, detection rules, request-based cost | Accepted |
| [0011](0011-ai-context-redaction-tools.md) | AI context and redaction limits: policy and preview defaults, token budget, redaction as the boundary, five read tools, loop caps | Accepted |
