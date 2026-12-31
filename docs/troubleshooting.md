# Troubleshooting Spar

See also: [User guide](user-guide.md) and [Security model](security-model.md).

## Where the logs are

- Spar's diagnostic log and crash reports: `~/.spar/logs`. Open it with **Settings > General > Open logs folder**. `spar.log` is the current log; `crash-*.log` files that are not empty are crash reports.
- Audit log (what you did): `~/.spar/audit.jsonl`.
- Counts of informers, subscriptions and sessions, and the version: debug panel, ⌘⇧D.

With `SPAR_HOME` set, these live in that directory instead of `~/.spar`.

## Cluster states

### Stuck on Connecting

A connection attempt is limited to 5 seconds, then fails. If it stays on Connecting, disconnect (right-click the cluster, or press **D** on it) and connect again.

For a context with a credential plugin, a timeout shows as **Auth expired**, not Unreachable. If the plugin opened a browser login, finish it, then press **Connect** again.

### Auth expired

The API server rejected your credentials, or the credential plugin failed or did not answer in time. Spar stops all watches for the cluster and does not retry, so that no login prompt appears on its own. Cached tables are cleared.

1. Refresh the credentials the way you normally do (for example `aws sso login`, `az login`, `gcloud auth login`).
2. Press **Connect** or **Reconnect**.

`kubectl --context <name> get --raw /version` in a terminal is a good check. Hover the cluster to read the error message.

At the moment a token expires, the plugin can run once without a click, so an SSO plugin may open one browser prompt.

### Unreachable

The API server did not answer: VPN down, private endpoint, firewall, DNS or proxy.

- Connect your VPN, then press **Reconnect**.
- If the cluster was working and then stopped answering, tables keep their data under an **Unreachable since ...** banner.
- Spar retries in the background only for a cluster that was Ready earlier in this run and does not use a credential plugin. Everything else waits for you.
- **Hide unreachable clusters** in Settings > General hides them from the lists.

### Degraded

Your account is not allowed to read at least one resource (Kubernetes RBAC). The cluster stays connected; the affected view says **No permission**. Check with `kubectl auth can-i list <resource> --context <name>`. If you can only read some namespaces, select one namespace in the pane.

## Credential plugins

### exec: executable ... not found

Spar could not find the plugin on its `PATH`. This shows as Auth expired.

- Check that it works in a terminal: `which aws kubelogin gke-gcloud-auth-plugin`.
- Spar reads `PATH` from an interactive login shell (`$SHELL`, else `/bin/zsh`) at startup, with a 3 second limit. A slow or interactive shell startup file can make this fail; Spar then adds only `/opt/homebrew/bin`, `/usr/local/bin`, `~/.local/bin` and `~/bin`.
- Restart Spar after installing a plugin or changing your shell configuration.
- Or give the full path in the kubeconfig's `command`.
- As a last resort, start Spar from a terminal so it inherits that environment: `/Applications/Spar.app/Contents/MacOS/spar`.

### SSO prompts

- **A browser login opened when you connected:** that is your plugin. Finish it, then press Connect again if the first attempt timed out.
- **The plugin needs you to type a code or password:** Spar gives plugins no terminal. Log in from a terminal first, then connect.
- **Wrong profile or account:** Spar takes `AWS_PROFILE`, `AWS_CONFIG_FILE` and similar from your login shell, not from a terminal session where you exported them by hand. Put them in your shell profile or in the kubeconfig's `env`.

## Kubeconfig problems

### A context is missing

- Check **Settings > Kubeconfig sources**. With none set, Spar uses `$KUBECONFIG` from your login shell, else `~/.kube/config`.
- In a folder source, hidden files, `*.bak` and `*.bak.*` files are skipped, as are subfolders and symlinks.
- A file that stops parsing keeps its clusters listed as invalid until you fix it.

### Relative certificate or key paths

Relative paths resolve against the directory of the kubeconfig file that contains them, as with `kubectl`. If you copied a kubeconfig without its certificate files, copy them too or embed the data (`kubectl config view --flatten`).

## Spar's own configuration

### config.yaml is malformed

A banner says Spar could not read `config.yaml`. Spar starts with defaults, so **your production and read-only tags are not applied** until you fix it. A copy of the file is saved next to it as `config.yaml.invalid-<timestamp>-...`.

1. Quit Spar.
2. Fix the YAML in `~/.spar/config.yaml`.
3. Start Spar.

Saving Settings while the banner is showing replaces the broken file with the current (default) settings. Fix the file first if you want to keep your entries. Changing a tag, the hotbar, or renaming a context also writes the file.

### Tags are not applied

- Look for the malformed-config banner above.
- A tag is bound to one kubeconfig file and context name. Renaming a context outside Spar, or moving its file, leaves the tag behind; set it again.
- Check the key under `clusters:`. It is the context name, or `name@file` for a repeated name.
- Edits to `config.yaml` take effect only after a restart.
- In `kubeconfigs:`, a leading `~/` works but variables such as `$HOME` or `$KUBECONFIG` are not expanded.

## Performance and data

### The first load of a big cluster is slow

The first visit to a resource type lists every object of that type before the table is complete (**Syncing ...**). On large clusters or slow links this takes seconds; later visits reuse the cache until the informer grace period ends (60 seconds by default, see Settings > General). Raise the grace period if you switch back and forth often.

### CPU and memory are empty

- **metrics-server is not installed:** the cluster does not serve `metrics.k8s.io`. Spar asks again after 5 minutes, or reconnect after installing it.
- **No permission to read pod or node metrics:** your RBAC does not allow listing `pods.metrics.k8s.io` or `nodes.metrics.k8s.io`.
- **metrics-server is unavailable:** it is installed but not answering. Check its pods: `kubectl -n kube-system get deploy metrics-server`.

### GPU views are empty

Spar shows accelerators that nodes advertise as resources (for example `nvidia.com/gpu`). Check the device plugin is running and `kubectl describe node` lists the resource. Family and product need node labels, such as those from GPU Feature Discovery.

### An action is refused

- **cluster is read-only:** remove the Read-only tag if you mean to change the cluster.
- **type the object name to confirm:** production delete.
- **cancelled by user:** you dismissed a macOS confirmation dialog.
- **secret values are masked:** press **Reveal** before editing a Secret.
- **secret values are hidden on production clusters** / **secrets cannot be edited on production clusters:** Spar neither shows nor saves Secret values where the cluster is tagged Production, so Reveal is disabled there. Use `kubectl`, or remove the tag if the cluster is not production.
- **too many open sessions:** close some log or shell tabs (limit 64).

### Settings, tags or hotbar will not save

If the message says `config.yaml was written by a newer Spar`, you ran a newer version earlier. Update Spar. It leaves the file untouched until then.

### Settings shows config warnings

Spar found keys it does not know in `config.yaml`, often a typo. Fix the key names; see the [config.yaml reference](user-guide.md#configyaml-reference).

## A Helm release is stuck in pending-rollback

If Spar quits or crashes while it is recording a stopped Helm action, or while it uninstalls a failed install, the latest revision can stay `pending-rollback` (its description starts with `Spar:`). `helm upgrade`, and Spar's Upgrade, then answer "another operation (install/upgrade/rollback) is in progress". Recover with either:

- `helm history <release> -n <namespace>`, then `helm rollback <release> <revision> -n <namespace>` with the revision you want (give the number), or Spar's **Rollback** on that revision;
- `helm uninstall <release> -n <namespace>`, or Spar's **Uninstall**.

## Gatekeeper warnings

Releases are signed with a Developer ID and notarized, so macOS should only ask you to confirm the first launch of a downloaded app. If it says the app is damaged or from an unidentified developer:

1. Delete the copy and download it again from the [Releases page](https://github.com/SeptBlast/spar/releases), or use Homebrew.
2. Compare the checksum with `SHA256SUMS`: `shasum -a 256 <file>.dmg`.
3. Check the signature: `spctl --assess --type execute --verbose /Applications/Spar.app`.

Do not strip the quarantine attribute to get past a failed check. A build you made yourself is not notarized.

## Reporting a bug

Open an issue on [GitHub](https://github.com/SeptBlast/spar/issues) with:

- the Spar version (About Spar, or ⌘⇧D) and your macOS version,
- steps to reproduce, what you expected and what happened,
- the relevant lines from `~/.spar/logs/spar.log`, and the crash report if Spar quit unexpectedly.

**Read what you attach.** Never post kubeconfig files, tokens, certificates or Secret values. Spar redacts credential-looking values in `spar.log` on a best-effort basis; crash reports are not redacted. Both, and the audit log, can contain cluster, namespace and object names and file paths; remove what you do not want public.

Security problems go through private reporting, not a public issue: see [SECURITY.md](../SECURITY.md).

## Where this lives

For maintainers:

- States, timeouts, retries: `internal/cluster/manager.go`, `health.go`, `internal/core/bootstrap.go`, `autherr.go`, `internal/cache/outage.go`
- Login shell `PATH`: `internal/shellenv/shellenv.go`
- Kubeconfig loading: `internal/cluster/kubeconfig.go`
- Malformed config, tags: `internal/core/bootstrap.go` (`loadConfig`), `internal/cluster/manager.go` (`bindTagsLocked`), `web/src/features/settings/ConfigErrorNotice.tsx`
- Metrics messages: `internal/core/metrics.go`, `web/src/features/resources/ResourceTable.tsx`
- Informer grace and access reviews: `internal/cache/manager.go`, `scope.go`
