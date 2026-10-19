# 0003: Backend-owned dynamic informer cache with pushed row diffs

- **Status:** Accepted, 2026-10-19

## Context
- k9s keeps a Go informer cache and polls it about every 2s. That's efficient, but the UI isn't reactive.
- Lens watches from the renderer into MobX stores. It's reactive, but the browser holds the cache, which costs memory at scale, and nothing is shared across views, clusters or AI.

## Decision
- The Go backend runs **dynamic** informers keyed by (cluster, GVR, scope). They start lazily, are reference-counted by subscriptions, and stop after a 60s idle grace period.
- The hub filters on the server and sends **precomputed rows**, coalesced into 150ms delta batches. It sends a resync when a client falls behind.
- Transforms strip `managedFields` and the last-applied annotation. Secrets are cached as metadata only.

Alternatives rejected: a thin proxy (as in Lens), because there's no shared cache for AI or cross-cluster views; and a SQLite store, which is heavier and has freshness problems, so it's deferred.

## Consequences
- Lists stay instant at 10k+ objects. The AI and cross-cluster features read the same cache.
- In server mode the cache runs as Spar's service account, so reads need per-user authorisation (see ADR 0005).
