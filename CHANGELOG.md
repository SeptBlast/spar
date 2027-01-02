# Changelog

All notable user-visible changes. Versions follow [Semantic Versioning](https://semver.org/); release notes on GitHub list every merged pull request.

## Unreleased

### Fixed
- AI **Diagnose** on a Deployment, StatefulSet, DaemonSet, ReplicaSet or Job now sends the status, events and logs of up to 3 of its pods, unhealthy ones first, so the model sees why they fail.
- The Settings dialog shows the `config.yaml` it saves to, also when `SPAR_HOME` points elsewhere, instead of always `~/.spar/config.yaml`.
- AI redaction no longer masks the batching limits of GPU inference servers (`max_batch_tokens`, `max_num_batched_tokens`, `max_prefill_tokens`, `max_batch_prefill_tokens`, `max_waiting_tokens`) as if they were credentials, so Diagnose can see the values behind a CUDA out-of-memory error.

## 0.1.0 (2027-01-02)

First public release: a signed and notarized universal macOS app, installable with `brew install --cask septblast/tap/spar`.

### Added
- AI **Ask** (**Ask…** in ⌘K): questions across connected clusters, by default those in the layout. The model reads them with five read-only tools (list, get, events, logs, PromQL), at most 12 calls in 6 turns per question; each call and its redacted result are shown, and **Stop** cancels. Each cluster's AI policy is checked at every tool call and model request, Secrets show only their key names, and it needs a provider that accepts tools.
- AI **Explain**: right-click in the YAML editor to explain the field under the cursor or the whole document, grounded in the cluster's own OpenAPI and CRD schema. A fix that Diagnose suggests for the object now shows only the lines it changes, with **Apply** (the same guards, confirmation, conflict view and audit as a manual save) and a `kubectl apply -f -` equivalent.
- AI **Diagnose**: a button on any object and **Diagnose <name>** in ⌘K send its status, events, logs, sanitised spec and related objects, redacted, to your AI provider, and show the streamed answer with its likely cause, evidence linked to objects, and next steps, with token counts and cost. By default you see exactly what will be sent before the first request to a provider. The cluster's AI policy applies, each request is audited without its content, and content logging (`ai.logContent`) is off by default.
- AI providers (**Settings > AI**): Claude, OpenAI or any OpenAI-compatible endpoint, and Ollama, with a **Test** button. AI is off until you add one; keys are kept in the macOS Keychain, never in `config.yaml`. Each cluster has an AI policy (`off`, `local-only`, `any`), `off` by default on production clusters. A new remote endpoint, marking a remote one **Local** or turning the preview off asks for confirmation in a macOS dialog.
- GPU metrics from the DCGM exporter, read through the cluster's Prometheus: a **GPU Util** column on the Nodes table, a per-GPU table (utilisation, framebuffer, temperature, power, XID errors) with charts on node details, and the utilisation and framebuffer of a pod's GPUs on pod details. Works with dcgm-exporter's names before and since 4.9.0.
- Metrics charts: CPU, memory, network and filesystem over the last 1h, 6h, 24h or 7d on pod and node details, and CPU and memory in each container section, from the cluster's Prometheus or Mimir. The last hour refreshes at the metrics poll interval; missing samples show as gaps.
- Metrics: CPU and Memory columns on the Nodes table, usage bars in node and pod **Resources** cards, and per-container usage in pod details, from metrics-server where the cluster has it. The Resources cards' **Usage** column (requested over allocatable) is renamed **Requested %**. CPU and Memory in the Pods and Nodes tables use the cards' units (`118.53`, `1.5Gi`, not `118525m`, `1536Mi`), and a usage bar's label shows the real share above 100%.
- Metrics sources: Spar finds each cluster's Prometheus or Mimir (reached through the API server) or uses the Service or URL you set in **Settings > Metrics**, with a tenant header, basic or bearer authentication and a **Test** button. Passwords and tokens are kept in the macOS Keychain, never in `config.yaml`.
- Cost: a **Cost** entry in the navigation tree prices what pods request, per namespace and per workload, per hour and per month, using the CPU, memory and GPU prices you set in **Settings > Prices** (`costs` in `config.yaml`), by default or per cluster (`clusters.<id>.costs`, which replaces the default prices for that cluster).
- Storage: the Overview shows storage per volume provider and StorageClass (claims, requested and bound capacity, usage of mounted volumes, and the free pool capacity a CSI driver publishes); the PersistentVolumeClaim table has a sortable **Used** column and the claim detail shows a usage bar, free space and inodes. Live usage comes from the kubelet through `nodes/proxy`; without that permission the rest still shows, with a notice. The Overview's GPU inventory, Storage and Totals sections collapse.
- YAML editor: problems against the connected cluster's own schema (unknown fields, wrong types, missing required fields, custom resources included) are marked by line as you edit, before you save. It never blocks Save.
- Warning events: the Overview counts the last hour's Warning events and links the objects they are about, and the pod ⚠ marker (table and detail) shows a pod's latest Warning event.
- Secret details: **Show values** (one key or all, decoded; binary values as base64) and edit one key in place. ConfigMap details: edit one key in place. A change made elsewhere since the value was loaded is reported as a conflict, not overwritten; the audit log records the key, never the value.
- GitOps views for Argo CD and Flux, shown where their CRDs exist: tables with sync, health and Ready state, an Application's resource tree, and a drift list. Argo CD Sync (revision, prune, dry run) and Refresh, and Flux Reconcile now (with Reconcile and reset retries for a HelmRelease), Suspend and Resume. Actions are refused on read-only clusters and audited; a pruning sync on a production cluster asks for the application's name.
- Security Center: **Security ▸ Posture** checks a connected cluster's workloads, RBAC, ServiceAccounts and namespaces, with a severity, the object and a suggested fix as a YAML diff that you can open in the editor (nothing is applied until you save). **Security ▸ Vulnerabilities** shows Trivy Operator reports per workload and per image where the operator is installed.
- Cloud accounts: **Connect cloud account…** finds your EKS, GKE and AKS clusters with your own `aws`, `gcloud` and `az` and adds the ones you pick as contexts in `~/.spar/kubeconfigs/`, without storing tokens or connecting. It runs only when you press a button, and asks in a macOS dialog before writing. AKS clusters that only have local accounts are listed but not added.
- Helm: releases in all namespaces with values, computed values, manifest, history and revision diffs; install and upgrade with a preview of the rendered objects; rollback and uninstall; HTTP(S) and OCI chart repositories with search over the cached indexes. Actions are refused on read-only clusters and audited without values or manifests; production clusters ask for the release name. Secret values in rendered manifests are masked.
- Port forwarding to Pods and Services, listening on `127.0.0.1` only. A forward reconnects on the same local port when its pod is replaced, for example by a rollout restart. Forwards can be saved; saved ones start only when you click. Refused on read-only clusters and audited. Pod and Service details have a **Forward…** button beside each TCP port.
- Workload and node actions: scale, rollout restart/pause/resume/undo with a revision picker, CronJob trigger and suspend, cordon/uncordon, and drain with a preview of evictions and PodDisruptionBudget blockers. They are guarded, audited, and available from the detail panel, the row menu and ⌘K.
- Logs (all pods) for Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and Services (and a label selector from ⌘K): one tab with a colour per pod and container, new pods joining during a rollout, a source filter, search and download. At most 50 containers stream at once.
- Debug containers: add an ephemeral container (`busybox` by default) to a pod and open a terminal in it. Guarded and audited.
- Node shell: a privileged shell on a node, off until you enable it per cluster (with a macOS confirmation). The pod is deleted when the tab closes; pods left by a crash are removed the next time you connect. Guarded and audited.
- Bulk delete is confirmed in the backend: on production clusters you type `delete <count>`, and failures are reported per object.
- Apache License 2.0, `NOTICE`, `SECURITY.md`, and third-party licence notices bundled in the app.
- Signed and notarized macOS releases (universal DMG) and a Homebrew cask.
- The version is shown in About Spar and the Debug panel, and recorded in each audit entry.
- Log Download opens a save dialog; logs load the last 1000 lines by default, with 100 / 10000 / All and a Since filter.
- Settings → Kubeconfig files: Rename, Namespace and Delete actions for each context.
- Unreachable clusters keep their cached tables and Overview under an "Unreachable since …" banner, with Reconnect.
- Diagnostic log and local crash reports in `~/.spar/logs` (Settings > General > Open logs folder); a banner after a crash.
- Opt-in update check (Settings > General > Check for updates), off by default.
- `config.yaml` has a `version`; unknown or misspelt keys are listed in Settings; `~/` works in `kubeconfigs:`.
- User guide, troubleshooting and security model documentation.

### Fixed
- AI **Diagnose** and Ask's log tool no longer stall on a node whose kubelet is unreachable: a log read gives up after 8 seconds, Diagnose sends the rest of the evidence and says the logs are unavailable, and evidence that cannot be read in time is reported in plain words instead of "context deadline exceeded".
- ⌘K lists the best match first: typing "Ask" selects **Ask…** instead of a resource kind.
- Dark theme: drop-down lists, such as those in **Settings**, are readable instead of white.
- AI pane: a new request clears the previous token count, and a request refused by the cluster's AI policy or permissions no longer offers **Retry**.
- Settings > Metrics: a password or token can be saved for a URL written with an uncompressed IPv6 address, a short IPv4 address or an explicit port such as `:0443` (it was reported as "Contexts changed"), and the field no longer takes typing while **Save** runs, which discarded it.
- Settings: if cluster IDs changed while Settings was open (a context renamed, or another cluster taking an ID), **Save** could give one cluster another's settings, including the Production and Read-only guards. Settings now stay with their kubeconfig file and context name. Changing a guard from the cluster menu is refused if the cluster changed while the confirmation was open.
- Helm: a `helm upgrade` running at the same moment as Spar records a stopped action, or uninstalls a failed install, can no longer leave two `deployed` revisions or a release without its objects. A stopped upgrade or rollback therefore leaves the replaced release as a `deployed` copy and a `failed` revision after it, so that `helm rollback` without a revision still goes back to it.
- Compare with…: the diff editor's models are released after the editor, without a console error.
- Settings: a tab taller than the dialog (General, on a small window) now scrolls inside the dialog instead of running under Save and off the screen.
- Credential plugins (`aws`, `kubelogin`, `gke-gcloud-auth-plugin`) are found when Spar is opened from Finder or the Dock.
- Disconnect during a connect no longer reconnects; expired credentials found by any call stop polling instead of re-running the plugin.
- Renaming a guarded context in the kubeconfig editor, or adding another context for a guarded server, keeps the read-only and production guards.
- Relative certificate and token paths in kubeconfigs, and contexts split across `$KUBECONFIG` files, connect like kubectl.
- Pod status: native sidecars no longer show `Init:x/y`; image, container-creation and unknown waiting errors and Failed pods are no longer shown as healthy; Restarts include sidecars.
- Merged compare: rows from every cluster can be selected, CPU and Memory belong to the right cluster, and bulk delete asks per production cluster.
- Unsaved YAML edits are not lost on selection changes, saves or reloads.
- Secret overview shows the type and key names (values stay masked).
- Terminal output no longer garbles multi-byte characters.
- CRD columns follow the listed version; faster detail loading and fewer duplicate informers.

### Security
- A crafted resource reference (with `..` in the group, version or resource) can no longer read a Secret unmasked and unaudited.
- Phase 0 hardening: cluster guard tags bound to their kubeconfig file and context; reloads tear down stale connections; native confirmation for clearing guards, adding kubeconfig sources, adding credential plugins and production scale-to-zero; complete, sanitized and rotated audit log; output and session limits; call timeouts; tighter CSP and webview hardening; dependency updates (`golang.org/x/net` v0.64.0, `monaco-editor` 0.58, `dompurify` 3.5).

### Changed
- Production clusters no longer reveal Secret values: Show, Edit and the YAML tab's Reveal are disabled for Secrets, and Secrets cannot be edited from the Secret editor or YAML there. Refused reveals are audited.
- Requires macOS 13 (Ventura) or later.
- Navigation: Network keeps Services, Endpoints, EndpointSlices and NetworkPolicies at the top, with Ingresses and IngressClasses in an **Ingress** folder and the Gateway API kinds in a **Gateway** folder. A folder appears only when the cluster serves one of its kinds.
