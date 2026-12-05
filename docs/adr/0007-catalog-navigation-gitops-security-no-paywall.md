# 0007: Cluster catalog, navigation tree, rich Pod detail, GitOps and Security built in

- **Status:** Accepted, 2026-10-20. Added at the project owner's request during Phase 1, with Lens screenshots as UX references.

## Context
The owner compared Spar's flat resource sidebar and cluster rail with Lens, and found Spar harder to navigate. Lens offers a provider-grouped cluster tree, a per-cluster navigation tree, container status dots, QoS in the Pod list and a rich Pod detail view. Lens also puts several capabilities behind paid tiers: cloud cluster import (AKS/EKS/GKE), Hotbar, Security Center, Argo CD and Flux views, and AI.

## Decision
1. These capabilities are Spar features. **None of them is paywalled, ever.**
2. **In Phase 1:**
   - the cluster catalog tree with provider detection, stable colours and a hotbar;
   - a per-cluster navigation tree driven by discovery, including Applications and Device Resources (DRA);
   - a Pod table with container status circles, QoS, links and metrics-server usage;
   - a rich Pod detail view;
   - resizable columns, detail panel and dock;
   - Light/Dark/System themes;
   - in-app settings and safe kubeconfig editing (validated, `.bak` copy kept, audited);
   - a cold-sync performance fix.
3. **In Phase 2:**
   - cloud account discovery for AKS, EKS and GKE using the user's own credentials;
   - Argo CD and Flux views with guarded, audited actions;
   - a Security Center with built-in posture checks, plus Trivy Operator reports when installed.
4. **Clean room (ADR 0001):** the screenshots are UX references only. Spar's code, icons and wording are its own. Vendor logos are not used; provider glyphs are drawn in-house.

## Consequences
- Phase 1 grows by 7 tasks (27–33). Basic metrics-server usage moves from Phase 3 to Phase 1, while charts stay in Phase 3.
- The Phase 2 plan must cover cloud discovery, GitOps and Security Center alongside the original ops features.
- Kubeconfig editing is a new mutating path. It is restricted to configured sources, validated before writing, backed up, and audited.
