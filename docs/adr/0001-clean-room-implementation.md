# 0001: Clean-room implementation, not a Lens fork

- **Status:** Accepted, 2026-10-19

## Context
Lens puts many features behind paid tiers. OpenLens is archived. One option considered was reverse-engineering Lens to unlock or recreate its paid features. That would mean getting around its licensing, which is neither legal nor sustainable.

## Decision
Build Spar from scratch. Lens, k9s, Freelens and Headlamp are references for features and UX only. Open-source code may be reused only as its licence permits, with attribution.

## Consequences
- More initial work than forking Freelens. In return we get full control of the architecture (backend cache, server mode, AI), which a fork wouldn't give us.
- No legal exposure to Mirantis licensing.
