# Spar user guide

Spar is a Kubernetes IDE for macOS. It uses your kubeconfig files and your own credentials, so what you can do in Spar is what your Kubernetes RBAC allows.

See also: [Troubleshooting](troubleshooting.md) and [Security model](security-model.md).

## Install

Spar needs macOS 13 (Ventura) or later, on Apple silicon or Intel.

With Homebrew:

```sh
brew install --cask septblast/tap/spar
```

Update with `brew upgrade --cask spar`.

Without Homebrew, download `Spar-<version>-universal.dmg` from [Releases](https://github.com/SeptBlast/spar/releases), open it and drag Spar to Applications. Releases are signed with a Developer ID and notarized by Apple. Each release lists the DMG's SHA-256 in `SHA256SUMS`:

```sh
shasum -a 256 Spar-<version>-universal.dmg
```

## First run

### Where clusters come from

Spar lists every context of its kubeconfig sources. With no sources configured, it uses the files in `$KUBECONFIG`, or `~/.kube/config` if that is unset. You can add files or folders in **Settings > Kubeconfig sources**. A folder loads every regular file in it, except hidden files and backups (`*.bak`, `*.bak.*`).

If two sources have a context with the same name, the later one is listed as `name@file`.

Spar watches the sources and reloads the list when files change.

### Nothing connects until you ask

Opening Spar does not contact any cluster. A cluster connects when you:

- click or expand it in the catalog tree,
- click it in the hotbar or press ⌥⌘1 to ⌥⌘9,
- press **Connect**, or choose **Connect** in its right-click menu.

After a restart, your panes come back with a **Connect** button. See [ADR 0008](adr/0008-no-implicit-cluster-contact.md).

The connection attempt has a 5 second limit.

### Credential plugins (aws, kubelogin, gke-gcloud-auth-plugin)

An app opened from Finder or the Dock gets a very short `PATH`. At startup Spar therefore runs your login shell (`$SHELL`, or `/bin/zsh`) once, as an interactive login shell, and takes its `PATH`. It also takes these variables if Spar does not already have them: `KUBECONFIG`, `AWS_PROFILE`, `AWS_CONFIG_FILE`, `AWS_SHARED_CREDENTIALS_FILE`, `GOOGLE_APPLICATION_CREDENTIALS`, `CLOUDSDK_CONFIG`, `AZURE_CONFIG_DIR`. It adds `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin` and `~/bin` if they exist. This step is skipped when Spar was evidently started from a terminal.

Plugins run without a terminal. A plugin that needs you to type something cannot prompt you; sign in from a terminal first (for example `aws sso login`), then connect.

## Cloud accounts

**Connect cloud account…** (under **Cloud accounts** in the catalog, or ⌘K) finds managed clusters with the command-line tools you already use and are signed in to:

| Tab | Tool | What you can choose |
|---|---|---|
| AWS (EKS) | `aws` | Profiles (**List profiles**) and regions; by default the current profile and its region |
| Google Cloud (GKE) | `gcloud` | Projects (**List projects**); by default `gcloud`'s current project |
| Azure (AKS) | `az` | Subscriptions (**List subscriptions**); by default `az`'s current subscription |

Spar runs these tools only when you press **List…**, **Discover** or **Add selected**, never at startup or in the background. **Cancel**, or closing the dialog, stops the running command. A missing tool is reported with how to install it, and a tool's own error (an expired sign-in, a missing permission) is shown with anything that looks like a credential removed. Sign in from a terminal (`aws sso login`, `gcloud auth login`, `az login`) and try again.

Tick clusters and press **Add selected**. Spar writes them to `~/.spar/kubeconfigs/eks.yaml`, `gke.yaml` or `aks.yaml` (mode `0600`) and switches that folder on as an extra source (`cloudKubeconfigs` in `config.yaml`). Your list of sources is not touched, so an empty list keeps following `$KUBECONFIG` or `~/.kube/config`. **Settings > Kubeconfig sources** shows the folder as a separate checkbox. Adding does not connect.

The entries match the vendors' own commands and hold no tokens:

- **EKS**, as `aws eks update-kubeconfig`: context named by the cluster ARN, credentials from `aws eks get-token`, with `AWS_PROFILE` when you used a profile.
- **GKE**, as `gcloud container clusters get-credentials`: context `gke_<project>_<location>_<name>`, credentials from `gke-gcloud-auth-plugin`, which uses `gcloud`'s active account.
- **AKS**: context named after the cluster, credentials from `kubelogin get-token --login azurecli`. Spar runs `az aks get-credentials --file -` (never `--admin`) to read the server address and CA certificate. Clusters without Microsoft Entra ID only have static certificates, which Spar does not store: add those yourself.

Connecting needs the matching plugin (`aws`, `gke-gcloud-auth-plugin` or `kubelogin`) on your `PATH`.

Before writing, Spar asks in a macOS dialog, listing the contexts to add or update, how each new one signs in, any change of profile or command (listed first), and the new kubeconfig source. **Cancel** writes nothing. Entries that are already up to date are only counted. An add too large to show in full is refused: pick fewer clusters at a time (at most 25 new or changed ones, fewer when their descriptions are long). If a file changes while the dialog is open, nothing is written.

Searching writes nothing; only **Add selected** does. Adding a cluster again sets its server, CA certificate and credential command in the existing entry, keeping the context's name, namespace and tags and anything else you added, such as `proxy-url`; the results say what would change, and the previous file is kept as a `.bak` copy. An EKS cluster found through two profiles can be added with only one of them, and rows that would change credentials are not ticked by **Select all**. **Select all** ticks only clusters not yet added, and no more than one confirmation can show; add them and it offers the next ones.

Nothing is removed by itself: contexts Spar added earlier that a complete search no longer finds are listed with a **Remove** button. A search that the tool reports as incomplete lists none. A new entry for a cluster that another context marks as production or read-only takes over that protection, whether that context uses the same API server or names the same cluster.

A GKE cluster whose IP endpoints are turned off is added with its DNS endpoint. If that endpoint does not allow external traffic, Spar says so: it is reachable only from a network that can reach it.

## Catalog and hotbar

The catalog on the left lists clusters grouped by kubeconfig source. Connected clusters move to a **Connected** group. A box at the top filters by name or provider.

Each cluster shows a colour, a provider mark (EKS, GKE, AKS and others), its state, and its production and read-only marks. The states are Connecting, Ready, Degraded, Unreachable, Auth expired and Disconnected.

- **Click** a cluster to connect and show it.
- **⌘-click** a cluster to connect it without changing what the panes show, or to disconnect it if it is connected. Several clusters can be connected at once.
- **Right-click** for Connect or Disconnect, Open in new pane, Pin to hotbar, Production, Read-only, Copy context name, Copy server URL and Edit kubeconfig.

With the keyboard, on a focused row: arrows move and expand, Enter or Space opens, **R** refreshes resource types, **P** pins or unpins, **D** disconnects.

The **hotbar** above the tree holds pinned clusters. Drag to reorder, or focus a slot and press Alt+← or Alt+→. The first nine slots answer to ⌥⌘1 to ⌥⌘9.

Sort order and **Hide unreachable clusters** are in **Settings > General**.

## Navigation

Expanding a connected cluster shows its navigation tree, built from what the API server serves: Overview, Applications (workloads grouped by their `part-of` or `name` labels), Nodes, Workloads, Config, Network (Services, Endpoints, EndpointSlices and NetworkPolicies, with **Ingress** and **Gateway** subfolders), Storage, Device Resources (DRA), Namespaces, Events, Access Control, [GitOps](#gitops-argo-cd-and-flux), Custom Resources and [Cost](#cost). Entries the cluster does not serve are hidden; Cost is always there.

Links in tables and details (for example Controlled By, Node, Namespace) open the target in the same pane. Go back and forward with ⌘[ and ⌘].

**⌘K** opens the command palette: switch cluster, go to a resource type, jump to an object in the current table, act on the selected object, and change view settings.

## Tables and filters

Tables update live.

- **Namespaces:** pick one or more, or All namespaces.
- **Label selector:** for example `app=web,tier!=db`. Applied on Enter or when you leave the field.
- **Search:** filters the listed rows as you type. Press `/` to focus it.
- **Columns:** show or hide columns with the **Columns** button. Click a header to sort. Drag a column edge to resize it; double-click the edge to fit.
- **Selection:** click a row to show it in the detail panel. Tick checkboxes and press **Delete selected** to delete several objects.

The Pods table shows a circle per container, and CPU and memory from metrics-server if the cluster has it.

With metrics-server installed, current usage also appears in:

- the Nodes table (**CPU** and **Memory** columns);
- a node's **Resources** card: a **Used** column with a bar of usage against allocatable;
- a pod's **Resources** card: a **Used** column with a bar against the limit, or against the request when there is no limit (no bar when neither is set);
- each container section of a pod's details.

Usage is read only while the table or detail is on screen, every *Metrics poll* seconds (Settings). Without metrics-server a one-line notice says so.

### Charts

With a [metrics source](#metrics-sources), details also chart usage over time:

| Detail | Charts |
|---|---|
| Pod | CPU, memory, network (received and transmitted), filesystem |
| Each container of a pod | CPU, memory |
| Node | CPU, memory, network, filesystem |

GPU nodes and pods have [GPU charts](#gpu-metrics) too.

Pick **1h** (the default), **6h**, **24h** or **7d**. A range ends at its last whole step, so the newest point can be up to 15 s old at 1h, 90 s at 6h, 6 min at 24h and 42 min at 7d: a very young pod can show *No data* on the long ranges. Pods (with their containers) and nodes each keep their own choice until you quit Spar. The last hour refreshes every *Metrics poll* seconds while the window is visible; longer ranges are read when shown, when you change the range and when you press **Refresh charts**. CPU is in cores (millicores below one) and sizes in binary units (Mi, Gi). A single sample with none around it is drawn as a point. A break in a line means there was no sample, for example before the pod started; it is not zero. A chart says *No data* when the source has no series for it, shows the source's problem when there is none, and notes when more than 50 series were cut off.

The charts use cAdvisor metrics (`container_*`) as the kubelet exposes them. Node charts read the node's own cgroup (`id="/"`). Where Prometheus does not keep it (kube-prometheus-stack drops series that belong to no pod), Spar adds up the node's containers instead and says so under the chart: that leaves out what the system uses outside containers. There is no node network chart then: pods on the host network each report the node's traffic, so a sum would be several times too high, and the chart is replaced by a line saying the node's own series are needed. A node's series are found by the `node` label, or, if Prometheus adds none, by `instance` being the node's name (Prometheus's own node discovery, as in the `prometheus` chart) or its internal address on port 10250. Node network leaves out virtual and cloud CNI interfaces (`lo`, `veth*`, `cali*`, `eni*`, `gke*`, `azv*` and the like); a bond is counted along with its member interfaces, so bonded nodes read about double. Some container runtimes report no filesystem usage per container.

## Detail panel

Selecting an object opens the detail panel with three tabs: **Overview**, **YAML** and **Events**. The action bar has Logs, Shell and Debug (pods), Logs (all pods) (workloads and Services), Shell (nodes), Edit, Delete, Copy name and Copy kubectl command.

**Delete** asks for confirmation. On a production cluster you must type the object's name (or `delete <count>` for several objects). Delete is refused on a read-only cluster.

## Editing YAML

Open the **YAML** tab, edit, and press **Save**. Spar replaces the object using the `resourceVersion` you loaded.

- If the object changes on the server while you have no edits, the editor reloads it.
- If it changes while you have edits, you see **Changed on server**. **Discard mine** loads the new version.
- If Save hits a conflict, a diff shows your text on the left and the server's on the right. Choose **Re-apply mine on latest**, **Discard mine** or **Cancel**.
- Leaving an edited YAML tab, or selecting another object, asks first. **Closing the window does not ask.**
- Scaling to zero replicas on a production cluster asks in a macOS dialog.

Secrets load with values shown as `***` and cannot be edited until you press **Reveal** and confirm. Revealing is written to the audit log. On a [production](#cluster-tags) cluster Reveal is disabled, so a Secret's YAML cannot be edited or saved there; use `kubectl` for that.

## ConfigMap and Secret values

The **Overview** tab of a ConfigMap or Secret lists its keys and lets you change one at a time (the pencil beside the key).

- Secret values stay hidden until you press **Show values**, or the eye beside one key. Each time is written to the audit log. **Hide values**, leaving the Overview tab or selecting another object discards them.
- Values that are not UTF-8 text are shown and edited as base64.
- A ConfigMap's `binaryData` keys are listed but not editable.
- Save changes only that key, and only if the object is unchanged since you loaded the value. Otherwise you are told and nothing is saved: cancel and open the value again. The audit log records the key, not the value.
- Editing is disabled on read-only clusters and for immutable objects. On read-only clusters Secret values are not shown either.
- On production clusters Secret values are never shown and Secrets cannot be edited. ConfigMaps can.

### Schema problems

Once you edit the YAML, Spar checks it against the schema the connected cluster serves (custom resources included) and marks, by line:

- unknown fields and wrong types, such as `replicas: "3"`;
- missing required fields, as warnings.

The list under the editor names each problem; click one to jump to it. The check only reads the cluster's OpenAPI schema and runs no admission webhooks. Opening the tab, or a reload from the server, checks nothing; a read-only cluster's YAML cannot be edited, so none is checked there. It never blocks **Save**: the API server has the last word, and can still refuse a value that has no marker (formats, ranges, cross-field rules). If the schema cannot be read you see **Schema check unavailable** and the reason. A manifest whose aliases expand enormously is only checked in part, and says so.

## Warning events

- The cluster **Overview** shows how many Warning events the last hour had and lists the objects they are about, newest first. Click one to open it.
- In the Pods table and the pod detail, ⚠ also marks a pod with a recent Warning event; hover it for the reason and message.

Both are read from the cluster every 30 seconds while shown; on a large cluster the first load can take a few rounds, shown as **Still loading events…**. Without permission to list and watch events in any selected namespace the Overview says so and pods have no event markers; namespaces you may not read are left out. The Overview covers the whole cluster, so it needs cluster-wide access.

## Storage

The cluster **Overview** has a **Storage** section with one card per volume provider (provisioner) and a row per StorageClass:

- **Claims**, with any that are pending or lost;
- **Requested** and **Bound** capacity of the claims;
- **Used**: what mounted volumes hold, and the share of their size;
- **Pool free**: the free capacity the CSI driver publishes (`CSIStorageCapacity`). Many drivers publish none.

The PersistentVolumeClaim table has a sortable **Used** column, amber past 80% and red past 90%, and a claim's detail shows a usage bar, free space and inodes.

Usage is known only for volumes mounted by a running pod. Spar reads it from each node's kubelet through the API server (`get` on `nodes/proxy`). Without that permission, or when a node is not ready or does not answer, a notice says so and everything else still shows. If a node rejects your credential, Spar stops reading usage until you reconnect, so that a sign-in plugin is not run again and again. Raw block volumes have no **Used** figure. A driver that does not report volume statistics leaves **Used** empty; one that shares a filesystem between volumes reports the whole filesystem for each.

The figures refresh at the metrics poll interval while shown. The **GPU inventory**, **Storage** and **Totals** headings collapse their sections until you quit Spar; a collapsed Storage section reads nothing.

## Cost

**Cost** in the navigation tree (also in **⌘K**) prices what pods **request**, not what they use. Set the prices first in **Settings > Prices**: a currency (default USD), a price per CPU core hour and per GiB of memory per hour, and GPU prices per hour, each between 0 and 1,000,000. With no prices, the view says so and links to Settings.

**Prices per cluster.** **Settings > Prices** has a **Prices for** selector: **Default**, or a cluster. A cluster uses the default prices until you untick **Use default prices**, which starts it with a copy of them. Its own prices then replace the default ones **entirely**: a price or GPU key that is only in the default is not used for that cluster. Ticking the box again returns it to the default. The Cost view says which prices it used, **Prices for this cluster** or **Default prices**, and **Edit prices** opens that cluster in Settings.

A GPU price is keyed by product (`H100`), family (`Hopper`) or `default`, and looked up in that order. A product key matches whole words of the node's product label: `H100` covers `NVIDIA-H100-80GB-HBM3`, but `L40` does not cover `NVIDIA-L40S` and `A10` does not cover `A10G`. When several keys match, the one with the most words wins, then the longest. A vendor name alone (`NVIDIA`, `AMD`) is not a product key. Keys that differ only by case are refused.

Two tables list the cost per namespace and per workload, most expensive first, per hour and per month (730 hours). A ReplicaSet counts for its controller (usually a Deployment) and a Job for its controller (usually a CronJob); a pod without a controller, and a static pod, shows as `Pod/name`. Pods that have succeeded or failed cost nothing; pending pods count.

- A GPU on a pending pod, or on a node you may not read, has no known product and uses the `default` price. Rows priced that way say **default GPU price**.
- A GPU with no price and no `default` costs 0 and is listed above the tables.
- **MIG workloads are overpriced:** each requested MIG slice is priced as a whole GPU, unless a key naming its MIG profile prices it. Rows with a slice priced as a whole GPU say **MIG slices priced as whole GPUs**. If the node's product label carries the MIG profile (such as `A100-SXM4-40GB-MIG-1g.5gb`), you can price the slice itself with a key like `MIG-1g.5gb`, which beats `A100`.
- Without permission to list ReplicaSets or Jobs, their pods stay under the ReplicaSet or Job. A notice above the tables says so, as it does when nodes may not be listed.

The view opens on the pane's namespace filter (all namespaces when there is none) and reads when opened, on **Refresh** and after you save Settings. Change the namespaces in its box; if you may only list pods in some namespaces, name them there. Namespaces you may not read, or that have no running or pending pods, are named above the tables.

If prices you edited by hand in `config.yaml` are invalid, Settings lists a warning and the Cost view shows the error until you fix them.

## Workload and node actions

Actions are in the detail panel's action bar, the row menu (right-click) and ⌘K. They appear only for the kinds they apply to, and they are disabled on read-only clusters. Every action is written to the audit log with its parameters.

| Kind | Actions |
|---|---|
| Deployment | Scale, Restart, Pause, Resume, Undo |
| StatefulSet | Scale, Restart, Undo |
| DaemonSet | Restart, Undo |
| ReplicaSet | Scale |
| CronJob | Trigger now (creates a Job named `<cronjob>-manual-<suffix>`), Suspend, Resume |
| Node | Cordon, Uncordon, Drain |
| Pod, Service | [Port forward](#port-forwarding) |

- **Scale** starts from the current replica count. Scaling to 0 on a production cluster asks you to type the object's name.
- **Undo** lists the rollout history (revision, change cause, images, age) and defaults to the previous revision.
- **Drain** first shows a preview: the pods that will be evicted and the pods that block the drain, with the reason (a PodDisruptionBudget, a pod with no controller, local storage, a DaemonSet pod). The preview updates as you change the options:
  - ignore DaemonSets (on by default);
  - delete emptyDir data;
  - force;
  - disable eviction;
  - grace period;
  - timeout (5 minutes by default).

  On a production cluster you type the node's name. The node is cordoned first. Progress shows in a dock tab, where **Cancel** stops the drain and leaves the node cordoned. Pods held by a PodDisruptionBudget are retried until the timeout.
- Several rows selected: **Delete**, **Restart**, **Suspend**/**Resume** and **Cordon**/**Uncordon** apply to all of them. Deleting on a production cluster asks you to type `delete <count>` for that cluster. Failures are listed per object.

## GitOps: Argo CD and Flux

A **GitOps** folder appears in the navigation tree when the cluster has Argo CD or Flux CRDs. Only the kinds the cluster serves are listed. These kinds no longer appear under Custom Resources.

| Kind | Columns | Actions |
|---|---|---|
| Argo CD Application | sync, health, revision, target cluster and namespace, last sync, operation | Sync, Refresh, Hard refresh |
| Argo CD ApplicationSet | status, project, generated applications, error message | none |
| Flux Kustomization, HelmRelease, GitRepository, OCIRepository, HelmRepository | Ready, revision, last applied, suspended, message | Reconcile now, Suspend reconciliation, Resume reconciliation; HelmRelease also Reconcile and reset retries |

- An Application's detail lists the resources it manages, by kind, with their sync state and, if Argo CD records it, their health. A name opens the object when the application deploys into the cluster you are looking at.
- **Sync** asks Argo CD to sync, as `argocd app sync` does (the previous operation's recorded state is cleared, so none of its options carry over). You can give a revision, **Prune** (delete resources that are no longer in Git) and **Dry run**. It is refused while another operation is requested, and for another revision while auto-sync is on. On a production cluster a pruning sync asks you to type the application's name; dry runs do not.
- **Refresh** makes Argo CD compare with Git again; **Hard refresh** also drops its cached manifests.
- **Reconcile now** does what `flux reconcile` does (without `--with-source`). Resume a suspended object before reconciling it. A HelmRelease that has run out of retries shows as Stalled and a plain reconcile does not retry it: use **Reconcile and reset retries**, which does what `flux reconcile hr --reset` does.
- **GitOps ▸ Drift** (also in ⌘K) lists Applications that are out of sync, degraded or missing, or that Argo CD cannot compare (sync `Unknown` with a comparison or spec error), with their out-of-sync resources, and Flux objects that are stalled or not ready, each with the controller's message. It reads when you open it and on **Refresh**.

Actions use your Kubernetes permissions: Spar patches the objects and never talks to the Argo CD API server, so Argo CD's own roles and sync windows are not checked by Spar (the Argo CD controller still applies sync windows).

## Helm

**Helm ▸ Releases** and **Helm ▸ Charts** are in a connected cluster's navigation tree and in ⌘K. Spar uses the Helm SDK: no `helm` binary is needed, and releases made with the Helm CLI show up.

**Releases** lists the latest revision of every release (all namespaces, or the one you type), and loads again on **Refresh** and after every Helm action. It needs permission to read the release Secrets. Open a release to see:

- **Overview**: status, chart and notes.
- **Values**: the ones you set, and the computed ones the templates saw.
- **Manifest**: the rendered objects. Secret values are shown as `***`.
- **History**: every stored revision (Spar keeps 10 on upgrade, like the CLI). **Diff** compares a revision with the latest (the latest with the one before); **Rollback** makes it current again as a new revision.

**Upgrade** opens the current values in an editor. Releases do not record which repository they came from, so check the chart (`repo/name` or `oci://…`; it is filled in when exactly one of your repositories has that chart) and the version (empty means latest). **Preview** renders the new revision with a server-side dry run and shows each added, changed and removed object (objects with `helm.sh/resource-policy: keep` show as kept, since Helm leaves them), the chart's hooks, and for an install the CRDs it creates if missing. **Upgrade** applies exactly the previewed chart; if the chart or the release changed since, you are asked to preview again. By default the editor's content replaces your values; tick **Merge over the current values** to override only what you type. You can also wait for resources to be ready and roll back on failure (5 minute limit).

**Charts** lists your repositories (**Add**, **Update**, **Remove**) and searches their cached indexes. Searching never contacts a repository; **Update** does, and opening a chart downloads it to show its README, versions and default values. OCI charts need no repository: enter the `oci://` reference. Private registries use your `helm registry login` or Docker credentials. **Install** works like Upgrade: values, preview, apply.

Spar applies charts as the field manager `helm`, the same as the Helm CLI, so releases move freely between Spar and `helm`. If you change a field of a Helm-managed object outside Helm (Spar's YAML editor or Scale, `kubectl edit`, `kubectl scale`, an autoscaler), a later upgrade that sets the same field fails with a conflict. Spar has no equivalent of the CLI's `--force-conflicts`. Put the value in the chart's values instead, or run that one upgrade with `helm upgrade --force-conflicts`.

Actions run in a dock tab with their progress. **Stop** (or closing the tab), disconnecting or making the cluster read-only stops the action: nothing more is sent, what was already sent is not undone, and an interrupted install or upgrade is recorded as failed. With **Roll back on failure**, Spar then rolls the upgrade back (or uninstalls the failed install) once, also after **Stop**, but not on a read-only or disconnected cluster; the tab says which happened and why. **Stop rollback** ends it. To keep a `helm upgrade` running at the same moment from leaving two revisions deployed, a stopped upgrade or rollback records it in two revisions: the stopped action's own number becomes a copy of the release that was deployed before it (**restored after a stopped action**, `deployed`), and the next number is `failed` and holds what was being applied. `helm rollback <release>` without a revision therefore still goes back to what was deployed before. This does not cover a `helm rollback` run while Spar is uninstalling a failed install. Nor does it cover a `helm rollback` without a revision that lands in the instant between those two writes: it deploys the stopped release, and its "Rollback to N" description then names a revision that has since been rewritten. Give the revision number if Spar is still recording a stopped action.

Guards:

- On read-only clusters, install, upgrade, rollback and uninstall are refused. Viewing and previews work. An action already running is stopped; only the release's own status is still [recorded](#cluster-tags).
- Spar applies changes as the field manager `helm`, like the CLI, so releases can be managed by both.
- On production clusters, rollback and uninstall always ask for the release name. Install and upgrade ask when the preview deletes an object or scales a workload to zero.
- Every action is audited with cluster, namespace, release, chart, version and revision, never with values or manifests.

## Security Center

**Security ▸ Posture** and **Security ▸ Vulnerabilities** are in a connected cluster's navigation tree and in ⌘K. Both only read, so they work on read-only clusters.

**Posture** checks the cluster when you open it and on **Refresh**; nothing is installed in the cluster and nothing runs in the background. It checks:

| Check | Severity |
|---|---|
| Privileged containers | critical |
| `cluster-admin` bound to anything but the control plane’s own identities (`system:anonymous`, `system:authenticated` and `system:nodes` count; the EKS add-on manager and kubeadm’s admin binding do not) | critical (high for a RoleBinding) |
| `hostPath`, `hostNetwork`, `hostPID`, `hostIPC` | high |
| Wildcard (`*`) RBAC rules in Roles and ClusterRoles you made | high |
| May run as root; privilege escalation allowed; Secrets as environment variables | medium |
| Namespace without a NetworkPolicy, or without an enforced Pod Security level | medium |
| Missing CPU or memory limits, `latest` or untagged images, missing probes | low |
| `default` ServiceAccount mounting its token | low |

Workloads are checked by their pod template, so replicas are not reported one by one. Pods with no controller, or a controller Spar does not know, are checked directly, once per controller. The namespace and ServiceAccount checks leave out `kube-system`, `kube-public` and `kube-node-lease`.

Filter by namespace, severity or check. Select a finding to see why it matters and the suggested change as a before and after diff. **Open in editor** loads the change into the object's YAML tab as unsaved edits; you review it and press **Save**, with the same guards as any edit. It is not offered for Pods and Jobs, whose specs cannot be changed, or for new objects such as a default-deny NetworkPolicy: use **Copy fixed YAML** (for Pods and Jobs, without what the cluster added, so that it can create them again). Some fixes contain placeholders (`REPLACE_WITH_VERSION`, `REPLACE_WITH_RESOURCES`, `REPLACE_WITH_API_GROUP`, `REPLACE_WITH_URL`, `REPLACE_WITH_PORT`), which Spar refuses to save in a workload or role until you replace them, or defaults you should adjust, and a default-deny policy blocks all traffic until you add allow rules.

If your account cannot list some resources, the view says which were not checked; choosing a namespace helps when you only have access to that one. Secrets are never read.

**Vulnerabilities** appears when the cluster serves the [Trivy Operator](https://github.com/aquasecurity/trivy-operator) reports. Spar runs no scanner. It shows vulnerability, configuration audit, exposed secret and RBAC assessment reports per workload (vulnerabilities also per image), with counts by severity. Open a group, then a report, to see its findings. The matched text of an exposed secret is never shown: the report’s YAML shows it as `***`, and such a report cannot be saved from Spar.

## Port forwarding

**Port forward…** is on Pods and Services: in the detail panel, the row menu and ⌘K, and **Forward…** beside each TCP port of a Pod's containers and of a Service (not on ExternalName Services, which have no pods). Pick a declared port or type any port number or name, and a local port (leave it blank to get a free one). Tick **Save this forward** to keep it.

- Spar listens on `127.0.0.1` only, so nothing else on your network can reach the forward. A local port that is already in use is refused.
- A Service forward goes to one ready pod behind the Service, on the port the Service's `targetPort` points to (named ports included).
- When the pod goes away, is replaced (for example by a rollout restart) or the stream breaks, the forward reconnects on the same local port. Open connections are cut; new ones wait up to 10 seconds for the new pod. A Pod forward waits for a pod with the same name. A Service's pod that only turns not ready keeps its connection while no other pod is ready.
- A connection to the cluster that stops answering (after sleep or a network change) is noticed when a new connection cannot be opened through it within 10 seconds; the forward then reconnects and serves that connection. If it is only busy, for example with a slow download, new connections get a second connection to the cluster and the download carries on.
- The **Port forwards** tab in the dock (⌘J, or ⌘K → Port forwards) lists forwards with their state (starting, active, reconnecting, error) and the last error, with **Copy address**, **Open in browser**, **Save** and **Stop**.
- **Saved** forwards are kept in `~/.spar/forwards.json` (mode `0600`), tied to the kubeconfig file and context name. They never start by themselves: connect the cluster and press **Start**. **Delete** removes a saved forward and leaves a running one alone. Renaming a context in Spar moves its saved forwards with it.
- Port forwarding is disabled on read-only clusters. Forwards stop when the cluster is disconnected or marked read-only, its credentials expire, its kubeconfig entry changes, or Spar quits. Spar allows 64 at once; failed ones do not count.
- On a cluster whose user runs a credential plugin (`aws`, `kubelogin`, `gke-gcloud-auth-plugin`), Spar does not keep retrying while the cluster is unreachable: once it has failed three times over at least 10 seconds (or twice over 45), the cluster is marked unreachable and its forwards stop, so a short network blip is ridden out. If only the port-forward connection fails, that forward ends in **error**. Reconnect and start it again.
- Your account needs `create` and `get` on `pods/portforward`, and `list` on `endpointslices` for Services.

## Logs

Press **L** on a pod, or use **Logs** in the detail panel. Logs open as a tab in the dock at the bottom (⌘J shows and hides the dock).

- **Container:** main, init and sidecar containers.
- **Tail:** 100, 1000 (default), 10000 lines, or All.
- **Since:** any time, last 5 minutes, last hour, last 24 hours.
- **Follow**, **Previous** (the previous instance of the container), **Timestamps**, **Wrap**.
- **Search**, with optional **Regex**, showing only matching lines or highlighting them.
- **Download** saves the lines the tab currently holds through a macOS save dialog. The file is readable only by you.

A tab keeps at most the log buffer size (100,000 lines by default); older lines drop off. Lines longer than 64 KiB are truncated. Scrolling up pauses Follow; **Jump to latest** resumes it.

### Logs of all pods

**Logs (all pods)** is on Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs and Services: in the detail panel, the row menu and ⌘K. On the Pods table, with a label selector set and one namespace chosen, ⌘K offers **Logs (all pods matching …)**. It works on read-only clusters.

- One tab merges every init and main container. Each line starts with `pod/container`, marked with that source's colour.
- Pods created while the tab is open (a rollout, a scale-up) join, and finished sources are marked **ended**; they leave the legend once their lines have left the log buffer.
- Click a source in the legend to hide or show its lines. **Container** narrows the tab to one container name. Search covers all sources; **Download** prefixes every line with `[pod/container]`.
- A stream that breaks while its container runs is reopened from the last line received; the source shows **reconnecting** meanwhile.
- At most 50 sources stream at once. Others are counted as **not shown** and start when one ends.
- **Tail** and **Since** apply to the pods there when the tab opened (100 lines each by default). Later pods are read from their start.

## Debug containers

**Debug** on a pod (detail panel, row menu, ⌘K) adds an ephemeral container and opens a terminal attached to it. Pick the container whose processes to share, the image (default `busybox`, set in Settings) and optionally a command (quotes and backslashes group arguments as in a shell; nothing is expanded). This works for distroless pods with no shell of their own.

A command that ends before the terminal attaches shows its log instead. Reloading the window closes open log, shell, debug, node shell and Helm sessions.

Ephemeral containers cannot be removed: each one stays in the pod spec until the pod is deleted. Debug is refused on read-only clusters, needs Kubernetes 1.23 or later, and permission for `pods/ephemeralcontainers` and `pods/attach`.

## Node shell

A node shell is off until you enable it for a cluster in **Settings → Clusters → Node shell** and approve the macOS dialog. **Shell** on a node then creates a pod named `spar-node-shell-…` in `kube-system`: pinned to the node, privileged, `hostPID` and `hostNetwork`, tolerating every taint. It enters the host's namespaces with `nsenter`, so commands run as root on the node.

The pod is deleted when you close the tab, when the shell exits, when you disconnect, or when the cluster is marked read-only or has node shell turned off. It also ends itself after one hour. A failed delete is retried; if it still fails, a banner names the pod and Spar tries again when the cluster reconnects. A pod left by a crash is removed the next time you connect to that cluster, even if the cluster is read-only by then. Spar only removes pods it created: each carries an owner id kept in `~/.spar/owner-id`, and the id of the running Spar, so a second Spar sharing `~/.spar` leaves your open shell alone (`~/.spar/instances/`).

## Shell

Press **S** on a pod, or use **Shell** in the detail panel. Spar runs `/bin/bash`, and `/bin/sh` if bash is missing, in a dock tab. Links printed by the pod open only after you confirm, and only `http` and `https`.

Shell is refused on read-only clusters, and marking a cluster read-only closes its open shells. ⌘W does not close a live shell tab; use its close button. After a restart, dock tabs come back disconnected with a **Reconnect** button. Spar allows 64 log, shell, debug and node shell sessions at once.

## Split panes, compare and diff

- **Split:** ⌘\ side by side, ⌘⇧\ stacked, up to four panes. ⌘1 to ⌘4 focus a pane, ⌘W closes it. Each pane has its own cluster, resource and filters.
- **Compare a type across clusters:** connect at least two clusters, then run **Compare <Kind> across clusters…** from ⌘K. If the columns match you get one merged table with a Cluster column; otherwise you get linked panes side by side.
- **Diff one object:** select it, run **Compare with…** from ⌘K, and pick the other cluster (and namespace or name if they differ). Status and server-managed metadata are left out, and Secrets are compared masked.

## GPU views

- The Nodes table shows the accelerator family and product, and chips to show all nodes, GPU nodes, or one family.
- A cluster's **Overview** has GPU totals (allocatable, requested, free) and an inventory by family and product, with a separate table for MIG slices.
- Node details show the node's accelerator and resource use.
- Hotbar tooltips show GPU totals from the last time you viewed that cluster's Overview or summary.

Spar recognises the NVIDIA (including MIG), AMD, Intel, Habana Gaudi, Google TPU and AWS Neuron resource names. Family and product come from node labels, such as those set by GPU Feature Discovery.

### GPU metrics

Where the cluster's [metrics source](#metrics-sources) holds the series of NVIDIA's [DCGM exporter](https://github.com/NVIDIA/dcgm-exporter), Spar shows what the GPUs are doing. It never scrapes the exporter itself: without Prometheus or Mimir the panels say that GPU metrics need it.

| Where | What |
|---|---|
| Nodes table | **GPU Util**: the mean utilisation of the node's GPUs, `—` for a node without. The column is hidden on clusters without DCGM, and Prometheus is not asked for it where no node has an NVIDIA GPU |
| Node details (nodes with an NVIDIA GPU) | A row per GPU or MIG instance: utilisation, framebuffer, temperature, power, last XID error, XID changes over 24 hours and the pod using it. A GPU with a XID error is red. Charts of utilisation, framebuffer, temperature and power |
| Pod details (pods asking for an NVIDIA GPU) | The pod's GPUs, with utilisation and framebuffer charts (drawn for a finished pod too) |

The table and the column refresh every *Metrics poll* seconds while shown. `—` means the exporter does not report that value; dcgm-exporter reports no utilisation for MIG instances. Field names from before and since dcgm-exporter 4.9.0 are both read.

**XIDs 24h** is an estimate: it counts the last code being replaced by another, and a code appearing on a GPU that had had no error series for an hour. The same code raised again is not counted, and a gap in scraping longer than an hour can count an old error again. The count is read on node details only; pod details show `—`. In a GPU shared by pods (time-slicing), a pod's row shows the framebuffer it uses without a total.

**One Prometheus or Mimir for several clusters** (a shared tenant) is not told apart: nodes and pods of the same name in another cluster match too, in these panels and in the [charts](#charts). Use a tenant or a source per cluster.

**Which node a GPU is on** is taken, in this order, from the series' `node` label, `kubernetes_node`, `Hostname` or `hostname` (the exporter's own; it is the node's name when the exporter has `NODE_NAME` set, as the Helm chart and GPU Operator do, and otherwise its pod's name), and last `instance`, when its host is the node's name or internal address. A value that names no node of the cluster is not used. If you may not list Nodes, the labels are believed as they are, except an `instance` that is only an IP address. If none names a node, its GPUs are not shown on any node: add a `node` label when scraping, for example this ServiceMonitor relabelling:

```yaml
relabelings:
  - sourceLabels: [__meta_kubernetes_pod_node_name]
    targetLabel: node
```

**Which pod uses a GPU** comes from `namespace` and `pod`, or `exported_namespace` and `exported_pod` when Prometheus renames the exporter's labels (the default without `honorLabels`). Where the renamed pair exists it wins, since `pod` is then the exporter's own pod. Nor is `pod` taken for a workload where another series of the same `job` has `exported_pod`, where its `container` is the exporter's (`exporter` in the Helm chart, `nvidia-dcgm-exporter` in the GPU Operator, so a workload container with one of those names is not shown), or where it names the exporter (`…dcgm-exporter…`, or the same as `Hostname`). The exporter must run with Kubernetes mapping on (`--kubernetes`); without it a running pod's panel says so. GPUs claimed through Dynamic Resource Allocation are not recognised: the panels appear for `nvidia.com/gpu`, `nvidia.com/gpu.shared` and `nvidia.com/mig-*` resources, and the column for nodes with those or with GPU Feature Discovery's `nvidia.com/gpu.present` label. The legacy `pod_name`/`pod_namespace` labels (`--use-old-namespace`) are not read.

## Settings

Open with **⌘,**. Theme, text size and cluster list options apply at once and are saved with the window layout. Everything else applies when you press **Save**, with no restart.

Per-cluster settings, including the Production and Read-only guards, stay with their kubeconfig file and context name. If cluster IDs change while Settings is open, Save keeps them with their contexts; where that moves a setting to another ID, Settings stays open and says so. Settings for a context that is no longer found are kept until it returns.

**A context renamed outside Spar starts without its guards.** Spar cannot tell that it was renamed: Production, Read-only and the other settings stay with the old name, and the new name has none until you set them again. Rename from **Settings → Kubeconfig files** to carry them over.

| Tab | What it has |
|---|---|
| General | Theme (System, Light, Dark), text size, cluster list sort and hiding, informer grace, log buffer, metrics poll, logs folder, debug container and node shell images |
| Kubeconfig sources | One absolute file or folder per line. `~/` is expanded. Empty means the defaults |
| Clusters | Production, Read-only, Node shell, colour and [AI policy](#ai-providers) for each cluster |
| Metrics | The [Prometheus or Mimir source](#metrics-sources) of each cluster |
| Hotbar | Order and unpin |
| Prices | Currency and the CPU, memory and GPU prices of the [Cost](#cost) view, by default and per cluster |
| AI | [AI providers](#ai-providers), the default one, the preview setting, redaction patterns and content logging |
| Kubeconfig files | Edit a kubeconfig; rename, delete or set the namespace of a context |

### Metrics sources

Spar reads [chart history](#charts) and GPU figures from the cluster's Prometheus or Mimir. It never stores metrics. Pick a cluster in **Settings > Metrics**:

| Source | What it does |
|---|---|
| Auto-detect | The default. Looks for a Service labelled `operated-prometheus=true`, then `app.kubernetes.io/name=prometheus`, then `app=prometheus,component=server`, and uses it if there is exactly one. With several, choose one of those listed. If you may not list Services cluster-wide, only the context's namespace is searched |
| Service | A namespace, Service, port, scheme and path prefix, reached through the API server with your kubeconfig credentials. Needs `get` on `services/proxy` in that namespace |
| Direct URL | An `https://` address, or `http://127.0.0.1` / `http://localhost` for a port-forward. A CA file under your home folder can be named; certificate checks cannot be turned off. Redirects are not followed |
| Off | No metrics source |

A **Tenant** is sent as `X-Scope-OrgID` (Mimir, Cortex). Basic and bearer authentication work only with a direct URL.

The password or token is kept in the macOS Keychain (service `dev.spar.metrics`), not in `config.yaml`. Settings only shows *Saved* or *Not set*. It belongs to the URL's scheme and host: if you change either, enter it again. **Save** stores it; if the kubeconfig contexts or the URL changed after you typed it, Save keeps Settings open and asks for it again. **Test** uses what you typed without storing it. A refusal by Prometheus is shown as such and does not disconnect the cluster.

A detected source is kept until you reconnect, or change the source or its secret. If none was found, Spar looks again after 5 minutes.

### AI providers

AI is off until you add a provider in **Settings > AI**. Spar sends nothing to a provider until you ask it to: **Diagnose**, **Explain**, **Ask** or **Test**.

| Preset | What it fills in |
|---|---|
| Claude | The Claude API and a Sonnet model |
| OpenAI | `https://api.openai.com/v1`; type the model name |
| Ollama | `http://localhost:11434/v1`, marked **Local**, no key; type the model name |

**Save** (and **Test**) asks in a macOS dialog before cluster data can go somewhere new: a provider added with, or moved to, an address that is not this machine (also OpenAI's and Anthropic's own), **Local** turned on for such an address, or the preview set to **never**. The dialog shows the whole URL, but approval is per origin (scheme, host and port): on a shared gateway, changing only the path is not confirmed again. A provider on this machine is exempt, also when marked **Local**. Model, price and key edits and removals do not ask.

Any other OpenAI-compatible endpoint works too. A URL must use `https://`, or `http://` only to `localhost`, `127.0.0.1` or `[::1]`. Redirects are not followed. **Local** is your own statement that requests stay on your infrastructure.

The API key is kept in the macOS Keychain (service `dev.spar.ai`), not in `config.yaml`, and Settings only shows *Saved* or *Not set*. It belongs to the URL's scheme and host: if you change either, enter it again. Keys and addresses in environment variables such as `ANTHROPIC_API_KEY` or `OPENAI_BASE_URL` are not used.

**Test** saves the AI settings and any typed key, then sends one small request with one tool. It reports the problem, or that the provider answers and whether it accepts tools (needed for Ask).

Each cluster has an **AI policy** on the Clusters tab: *off*, *local only* (only providers marked Local) or *any provider*. Unset, it is off for clusters tagged Production and any otherwise; choosing *any* on a cluster that is not Production leaves it unset, so tagging it Production later turns AI off. Allowing more than before asks for confirmation in a macOS dialog.

### Diagnose

Press **Diagnose** in an object's detail panel, or choose **Diagnose <name>** in ⌘K. Spar reads, from the connected cluster: the object, the events of it and its owners, for a pod the last 200 log lines of each container (and of the previous one after a restart), for a Deployment, StatefulSet, DaemonSet, ReplicaSet or Job the same of at most 3 of its pods (unhealthy ones first) with their status and events, and related objects (node, volume claim and volume, Services and their endpoints, autoscaler, disruption budget, network policies). Secret values are removed and the text is [redacted](#ai-providers) and cut to fit the model's context window; a list of related objects too long to read in full is marked `[truncated]`. The provider and your redaction patterns are read again right before sending. To include another pod of a workload, diagnose that pod.

With the preview setting **first** (the default) or **always**, a window shows the exact request and the provider; **Send** sends exactly that, and **Cancel** sends nothing. With **first**, previews stop once the provider has replied to a previewed request. A preview expires after 10 minutes, or when the provider or redaction patterns change. The reply streams into the **AI** tab and ends with the likely cause, the evidence (names link to the objects) and next steps, with the tokens used and, if the provider has prices, the cost. A suggested patch can be reviewed and applied; see [Suggested fixes](#suggested-fixes). **Stop**, closing the detail panel, selecting another object or focusing another pane ends a running request; stopped while the evidence is still being read, nothing is sent. A log that cannot be read is sent as `[logs unavailable: …]`.

The cluster's AI policy is checked for every request. Diagnose works on read-only clusters. Each request is written to the [audit log](#audit-log) with the provider, model, object and token counts, never the content; with content logging on, the redacted request and the reply also go to `~/.spar/ai-content.log` (`0600`, rotated like the audit log). Providers report token usage at the end of a reply, so a stopped (`result: cancelled`) or failed (`result: error`) request may be recorded with no token counts and the detail `token usage unknown`: the usage is unknown, not zero.

### Ask

Choose **Ask…** in ⌘K and type a question. The checkboxes set its scope, by default the clusters shown in your panes; only connected clusters are listed and Ask never connects one. The provider must accept tools (**Test** in Settings checks this).

The model can only read: list objects (without spec and annotations), get one object, read events, read up to 500 lines of a pod's log, and run PromQL on the cluster's metrics source (now, or over 1h, 6h, 24h or 7d; at most 50 series). A Secret shows only its type and key names, whatever you may reveal yourself. Results are redacted like Diagnose's and cut at 32 KiB with `[truncated]`. Each call is listed with its result, collapsed. A question gets at most 12 tool calls in 6 model turns, then one last request for the answer. Listing and getting use Spar's cache of a table you have open, else a live read; your RBAC applies, and a refused read is told to the model. Only resource types the cluster's discovery lists can be read. A live list is read 100 objects at a time, at most 1,000; events at most 2,500, shown newest first among those read, and marked `[truncated]` when there are more.

The preview settings apply to the first request of a question: it shows your question and the tool definitions. **Later requests of the same question send tool results without another preview**; the list of calls shows what they were. The AI policy is checked at every tool call and model request, so a cluster turned *off* (or *local only* for a provider not marked Local) is not read, and a conversation that already holds its data is not sent again. Each model request is audited with the clusters read so far (before any read, the first in scope). **Stop** or closing the dialog cancels the request and any running read; closing also ends the conversation.

### Explain

In the **YAML** tab, right-click and choose **Explain this field** (the field the cursor or selection starts on) or **Explain this document**. The answer appears below the editor (also in the **AI** tab) and your unsaved edits stay. Spar sends what the cluster's schema says about the field (type, description and its fields; **unknown** if the schema does not declare it) and the object as it is on the server, not your editor text, with Secret values removed and the rest [redacted](#ai-providers). The preview setting, cluster policy and audit apply as for Diagnose.

### Suggested fixes

When Diagnose suggests a fix for the object you asked about, Spar shows the lines it would change against the live object, as Apply reads the patch (comments and layout are dropped, and `status` and the last-applied annotation stay as they are). **Apply** saves it like the YAML editor does: read-only clusters are refused, and production confirmations and the audit log apply. It is applied against the version of the object the model was shown, so if the object changed since, you get the conflict view; **Discard mine** there drops the suggestion. The `kubectl apply -f -` equivalent can be copied; it runs against kubectl's current context.

A suggestion is shown as text only, without Apply, if it is not exactly this object (kind, name and namespace), if the object is a Secret, if Spar hid or changed any of its values before sending it (a password in an environment variable, or a match of your redaction patterns), if it holds `[REDACTED]` or `[truncated]` values, if the object did not fit the model's context whole, or if the object holds characters that redaction changes (such as Windows line endings or invisible format characters).

### Cluster tags

- **Production:** red accent, typed confirmation before delete, a dialog before scaling to zero, and [Secret values](#configmap-and-secret-values) are never shown or edited.
- **Read-only:** Spar refuses Apply, Delete, Shell, Debug and node shells for the cluster. If you set it (or disconnect) while a Helm action is running, the action stops, and Spar still writes that release's own release Secrets, nothing else, to record what really happened. That can run your credential plugin once more.
- **Node shell:** allows the privileged [node shell](#node-shell). Turning it on asks for confirmation, as does changing the node shell image.
- **Colour:** any CSS colour, instead of the automatic one.

Tags are a safety net in Spar only. They do not change what your credentials can do with other tools. Removing a tag asks for confirmation in a macOS dialog.

A tag belongs to one context in one file. A context with the same name in another file does not inherit it.

### Kubeconfig editor

Spar only reads and writes files under your configured sources. Saving checks that the file is a valid kubeconfig with at least one context, keeps the previous version as `<name>.bak.<UTC time>` (the newest five), and writes the file with mode `0600`.

Spar asks in a macOS dialog before a save that adds or changes a credential plugin, or that would drop or move cluster protection. When you rename a tagged context, its tags and hotbar slot follow it. Deleting a context keeps its cluster and user entries.

### Intervals

| Setting | Default | Range | Meaning |
|---|---|---|---|
| Informer grace (seconds) | 60 | 10 to 3600 | How long a watch keeps running after nothing shows it |
| Log buffer (lines) | 100,000 | 1,000 to 1,000,000 | Lines a log tab keeps; applies to tabs opened afterwards |
| Metrics poll (seconds) | 30 | 5 to 600 | How often the Pods and Nodes tables and pod and node details ask metrics-server, and the Storage views and claim table and detail read usage; also how often the 1h charts refresh |

## Keyboard shortcuts

Single-key shortcuts are ignored while you type in a field, the YAML editor or a terminal, and while a dialog is open.

| Keys | Action |
|---|---|
| ⌘K | Command palette |
| ⌘, | Settings |
| ⌘J | Show or hide the dock |
| ⌘⇧D | Debug panel (informers, subscriptions, sessions, version) |
| ⌘= (or ⌘+), ⌘-, ⌘0 | Text larger, smaller, reset |
| ⌥⌘1 to ⌥⌘9 | Hotbar slot |
| Alt+← / Alt+→ | Reorder the focused hotbar slot |
| ⌘\ / ⌘⇧\ | Split pane right / down |
| ⌘1 to ⌘4 | Focus pane |
| ⌘W | Close pane (or the dock tab when the dock has focus) |
| ⌘[ / ⌘] | Back / forward in the pane |
| J / K | Next / previous row |
| Enter | Open details |
| Esc | Close details |
| / | Focus search |
| E | Edit YAML |
| L | Logs |
| S | Shell |
| ⌃D | Delete (asks first) |

## Audit log

Spar records changes and sensitive actions in `~/.spar/audit.jsonl`, one JSON object per line, mode `0600`. The file rotates at 10 MiB; `audit.jsonl.1` to `.5` are kept.

Recorded actions (`verb`): `connect`, `disconnect`, `set-tags`, `save-settings`, `kubeconfig-write`, `apply`, `delete`, `reveal-secret`, `open-logs`, `exec`, `debug`, `node-shell`, `node-shell-delete`, `node-shell-cleanup`, `port-forward-start`, `port-forward-stop`, `port-forward-save`, `port-forward-delete-saved`, `helm-install`, `helm-upgrade`, `helm-rollback`, `helm-uninstall`, `helm-repo-add`, `helm-repo-remove`, `helm-repo-update`, `argocd-sync`, `argocd-refresh`, `flux-reconcile` (`detail` says `reset=true` or `false`), `flux-suspend` (`detail` says `suspend=true` or `false`), `cloud-scopes`, `cloud-discover`, `cloud-add`, `set-ai-key` (the provider, never the key), `test-ai-provider`. A Helm action is recorded when it starts and again when it ends. Failed and refused attempts are recorded too.

Fields: `ts` (UTC), `user` (your macOS user name), `cluster`, `verb`, `group`, `version`, `resource`, `namespace`, `name`, `container`, `command`, `detail`, `result` (`ok` or `error`), `error`, `appVersion`. Empty `container`, `command`, `detail`, `error` and `appVersion` are omitted.

The log does not contain object contents, Secret values, Helm values or manifests, log lines or what you type in a shell. It is a local record, not tamper-proof. If writing it fails, the action still runs.

```sh
jq -c 'select(.verb=="delete")' ~/.spar/audit.jsonl
```

## Logs folder and crash reports

Spar keeps its own diagnostic log and local crash reports in `~/.spar/logs`. Open it with **Settings > General > Open logs folder**. Nothing is sent anywhere. These are Spar's logs, not your pods' logs.

- `spar.log`: JSON lines. It rotates at 10 MiB; `spar.log.1` to `.5` are kept. Set `SPAR_LOG_LEVEL=debug` in Spar's environment for more detail.
- `crash-<UTC time>.log`: the Go runtime's report of a crash, with stack traces. The newest 10 are kept. An empty one is normal while Spar is running.

## Update check

Spar can check GitHub for a newer release. The check is opt-in: unless you turn on **Settings > General > Check for updates**, or press **Check now** there, Spar does not contact GitHub. When it is on, Spar checks at launch and once a day, never more than once an hour. It only tells you that a newer version exists; you install it with Homebrew or from the DMG. See [Security model](security-model.md#update-check).

## config.yaml reference

Spar reads `~/.spar/config.yaml` at startup. Set `SPAR_HOME` to use another directory. You do not need to edit it: Settings writes it. If you do edit it by hand, quit Spar first, because it does not watch the file and overwrites it on the next save (comments are not kept).

```yaml
version: 1
kubeconfigs:
  - /Users/me/.kube/config
  - /Users/me/.kube/configs/
clusters:
  prod-eu:
    production: true
    readOnly: false
    color: "#0f766e"
    costs:
      cpuCoreHour: 0.05
      gpuHour:
        H100: 3
    file: /Users/me/.kube/config
    context: prod-eu
hotbar:
  - prod-eu
informerGraceSeconds: 60
logBufferLines: 100000
metricsPollSeconds: 30
ai:
  providers:
    - name: Ollama
      kind: openaicompat
      baseURL: http://localhost:11434/v1
      model: llama3
      local: true
  default: Ollama
  preview: first
costs:
  currency: USD
  cpuCoreHour: 0.04
  memoryGiBHour: 0.005
  gpuHour:
    H100: 2.5
    default: 1
```

| Key | Type | Meaning |
|---|---|---|
| `version` | number | Format version of the file, currently 1. Spar maintains it |
| `kubeconfigs` | list of paths | Files or folders: absolute paths, or starting with `~/`. Variables such as `$HOME` are not expanded. Empty: `$KUBECONFIG`, else `~/.kube/config`. Contexts from [cloud accounts](#cloud-accounts) are switched on separately |
| `cloudKubeconfigs` | bool | Also load `~/.spar/kubeconfigs`, the clusters added from cloud accounts, whatever `kubeconfigs` says |
| `clusters` | map | Tags, keyed by cluster ID: the context name, or `name@file` when repeated |
| `clusters.<id>.production` | bool | Production guard |
| `clusters.<id>.readOnly` | bool | Read-only guard |
| `clusters.<id>.nodeShell` | bool | Allow privileged node shells |
| `clusters.<id>.color` | string | CSS colour |
| `clusters.<id>.costs` | map | This cluster's own prices, with the keys of `costs`, used instead of `costs` entirely |
| `clusters.<id>.file` | path | Kubeconfig file the entry is bound to. Spar maintains it |
| `clusters.<id>.context` | string | Context name the entry is bound to. Spar maintains it |
| `hotbar` | list of IDs | Pinned clusters in order |
| `informerGraceSeconds` | number | See [Intervals](#intervals); omitted or 0 means the default |
| `logBufferLines` | number | Same |
| `metricsPollSeconds` | number | Same |
| `clusters.<id>.metrics` | map | [Metrics source](#metrics-sources): `mode` (`auto`, `service`, `url`, `off`), `namespace`, `service`, `port`, `scheme`, `pathPrefix`, `url`, `tenant`, `auth` (`none`, `basic`, `bearer`), `username`, `caFile`. Never a password or token |
| `ai.providers` | list | [AI providers](#ai-providers): `name`, `kind` (`anthropic`, `openaicompat`), `baseURL`, `model`, `local`, `contextWindow`, `priceInPerMTok`, `priceOutPerMTok`; `keySaved` and `toolUse` are maintained by Spar. Never an API key: one written here is ignored and removed on the next save |
| `ai.default` | string | Provider used unless you pick another; omitted means the first |
| `ai.preview` | string | `always`, `first` (default) or `never`: when to show what will be sent |
| `ai.redact` | list | Your own redaction patterns (Go regular expressions) |
| `ai.logContent` | bool | Keep the redacted requests and replies on disk |
| `clusters.<id>.aiPolicy` | string | `off`, `local-only` or `any`; omitted means `off` for production clusters, else `any`. Any other value counts as `off` |
| `debugImage` | string | Debug container image; omitted means `busybox` |
| `nodeShellImage` | string | Node shell image; omitted means `busybox` |
| `costs.currency` | string | Label of the [Cost](#cost) view's amounts; omitted means `USD` |
| `costs.cpuCoreHour`, `costs.memoryGiBHour` | number | Price per requested CPU core and GiB per hour, 0 or more |
| `costs.gpuHour` | map | Price per GPU per hour, keyed by product, family or `default` |

**Versions and unknown keys.** A file without `version` is from an older Spar and is migrated on load. If the file has a newer version than this Spar knows, Spar reads what it understands, never rewrites the file, and refuses to change settings, tags, the hotbar or context names until you update Spar.

Unknown keys are reported as warnings in Settings and in `spar.log`, with a suggestion where one looks like a typo. Unknown top-level keys are kept when Spar saves the file; unknown keys inside a `clusters` entry are dropped. A key that differs only in letter case, such as `readonly`, is applied and rewritten with the correct spelling.

An entry without `file` and `context` (hand written) is bound to whichever context has that ID when Spar loads it. An entry whose context is not currently found may be renamed to a key starting `unbound/`; it applies again when the context returns.

If the file cannot be parsed, see [Troubleshooting](troubleshooting.md#configyaml-is-malformed).

## Where this lives

For maintainers:

- Install, release: `packaging/homebrew/spar.rb.tmpl`, `scripts/release/`, `.github/workflows/ci.yml` (release stage)
- Kubeconfig loading, watch, edits: `internal/cluster/kubeconfig.go`, `watch.go`, `kubeconfig_edit.go`
- Connect rules and states: `internal/cluster/manager.go`, `health.go`, `docs/adr/0008-no-implicit-cluster-contact.md`
- Login shell environment: `internal/shellenv/shellenv.go`
- Settings, tags, confirmations: `internal/core/settings.go`, `guard.go`, `guardcarry.go`, `core.go`, `objects.go`
- Config file: `internal/config/`; audit log: `internal/audit/audit.go`, `internal/core/core.go`
- Logs folder, crash reports, update check: the `DiagnosticsInfo`, `OpenLogsFolder` and `CheckForUpdates` bindings in `internal/transport/wails/` and the packages they call
- Catalog, hotbar, keys: `web/src/features/catalog/`, `features/keyboard/useKeymap.ts`, `features/palette/commands.ts`, `app/usePaneHistoryKeys.ts`, `features/dock/Dock.tsx`
- Tables, details, editor: `web/src/features/resources/`, `features/details/`, `features/editor/`, `features/actions/`
- Logs and shell: `internal/ops/`, `web/src/features/logs/`, `features/terminal/`, `features/dock/dockStore.ts`
- Cloud accounts: `internal/cloud/`, `internal/core/cloud.go`, `web/src/features/cloud/`
- Helm: `internal/helm/`, `internal/core/helm.go`, `web/src/features/helm/`
- GitOps: `internal/core/gitops.go`, `internal/resources/gitops.go`, `web/src/features/gitops/`
- Port forwarding: `internal/forward/`, `internal/core/forward.go`, `web/src/features/forwards/`
- Compare: `web/src/features/compare/`; GPU: `internal/resources/accelerator.go`, `web/src/features/gpu/`, `features/overview/`
