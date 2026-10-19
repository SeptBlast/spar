# 0006: GPU-first display and multiple live contexts are Phase 1 scope

- **Status:** Accepted, 2026-10-20 (added at the project owner's request during Phase 1)

## Context
The main users run GPU fleets (L40S, H100 and B200 nodes across several clusters). Lens treats GPUs as just another extended resource: a node table doesn't show which nodes carry accelerators or what kind, and node details list GPUs only in raw capacity output, if at all.

Users also routinely compare clusters, for example UAT against prod, or the same model deployment on two GPU clusters. Lens's single "current context" makes that a matter of switching back and forth.

## Decision
1. **GPU-first, in Phase 1.**
   - Accelerators are a first-class resource next to CPU, memory and ephemeral storage.
   - Spar detects vendor, family and product from GPU Feature Discovery, vendor and cloud labels, with a built-in product→family table as a fallback.
   - Node rows carry an accelerator descriptor, which drives an in-house accelerator icon and family badge (no vendor logos).
   - GPU counts appear wherever CPU, memory and ephemeral storage appear: node and pod Resources cards, pod tables, and cluster totals.
   - A cluster overview shows the GPU inventory by family.
   - Utilisation (DCGM) stays in Phase 3, shown in the same places.
2. **Multiple live contexts, in Phase 1.**
   - Several clusters can be connected and visible at once, in up to 4 split panes.
   - Compare mode shows one resource type across clusters, merged or side by side.
   - Any object can be diffed against its counterpart in another cluster.
   - Each pane keeps its own cluster's production and read-only guards.

## Consequences
- Three tasks are added to the Phase 1 plan (24–26). Task 19 builds the UI as panes from the start, so splitting doesn't need a rewrite.
- The backend already supports this: per-cluster connections and informers (ADR 0003) and multi-cluster queries. It only needs accelerator detection and two summary calls.
- Per-node "requested GPUs" comes from listing pods with a field selector when asked for, not from a cluster-wide pod informer, which keeps memory flat on large clusters.
