# Spar security model

Spar is a desktop app that acts on your clusters with your credentials. This document says what it trusts, what it enforces, and where the limits are.

## Trust boundaries

```
Webview (React UI)  <-- Wails bindings -->  Go backend  <-- TLS -->  Kubernetes API servers
   untrusted input:                           |
   cluster content                            +-- kubeconfig files, credential plugins
                                              +-- ~/.spar (config, audit log, logs)
```

**The Go backend** holds the credentials, talks to clusters and writes files. The webview never receives kubeconfig credentials for connecting. It does receive kubeconfig file text when you open the kubeconfig editor, and Secret values when you reveal them.

**The webview** renders the UI from assets bundled in the app. There is no listening network port in a release build; the UI calls Go through in-process Wails bindings.

**Cluster content is untrusted input.** Object names, fields, events, log lines and shell output may be chosen by whoever can write to the cluster. Log lines are rendered as text, never as HTML. Links printed in a shell can only be `http` or `https` and open after you confirm.

**Kubeconfig files and credential plugins are trusted code.** A kubeconfig can name a program that runs as you when you connect. Treat a kubeconfig from someone else like a script from someone else.

**Kubernetes RBAC is the authority.** Spar cannot do more than your credentials allow.

**Volume usage and `nodes/proxy`.** Live volume usage is read from each kubelet through the API server's node proxy. `nodes/proxy` is a powerful permission: it reaches the whole kubelet API, and in many clusters lets its holder run commands in pods on that node. Spar uses it only to `GET` `/api/v1/nodes/<node>/proxy/stats/summary`, from the Storage section, the claim table and claim details, and nothing from the reply but claim names and their byte and inode counts is kept. You do not need to grant it for Spar to work: without it, usage is left out with a notice.

**Out of scope:** an attacker who already controls your macOS account. They can read your kubeconfigs and Spar's files directly.

## What the backend enforces

These checks are in Go, so the UI cannot skip them.

| Control | Behaviour |
|---|---|
| Explicit connect (ADR 0008) | Only Connect dials a cluster. Every other call fails on a cluster that is not connected. A failed first connect and credential-plugin contexts are never retried in the background |
| Production Secrets | Revealing a Secret is refused (and audited as refused), and so is writing one: Apply and single-key edits. Masked reads work. `kubectl` and other tools are not affected |
| Read-only tag | Apply, single-key edits, Delete and Shell are refused. Open shells are closed when the tag is set |
| Production delete | The delete request must carry the object's name |
| Scale to zero | On a production cluster, needs a native dialog |
| Helm | Install, upgrade, rollback and uninstall are refused on read-only clusters. On production, rollback and uninstall need the release name; install and upgrade need it when the rendered change deletes an object or scales a workload to zero. An apply is refused if the chart or release differs from the preview. Tagging a cluster read-only stops a running action before its next request, and no automatic rollback follows. Secret values in rendered manifests are masked; the Helm SDK's log records are not written to `spar.log`. Helm uses the connection you opened |
| Native confirmations | Removing a Production or Read-only tag; adding a kubeconfig source; adding or changing an `exec` or `auth-provider` user; a kubeconfig edit that drops or adds a route around cluster protection; adding clusters found by cloud discovery (one dialog listing the contexts, how they sign in, every credential change and the new source; an add too large to show in full is refused) |
| Secret masking | Values are replaced by `***` unless you reveal. Informer caches for Secrets hold metadata only. An edit that still contains `***` is refused |
| File access | Only files under configured kubeconfig sources that are kubeconfigs can be read or written. Symlinks cannot lead out of a folder source |
| Audit | Connects, tag and settings changes, kubeconfig writes, Apply, Delete, Secret reveal, log and shell sessions, Helm actions and repository changes, including refused and failed ones. Never Helm values or manifests |
| Limits | 64 sessions; capped log lines and batches; time limits on calls |

Native dialogs are drawn by macOS, not the webview, default to **Cancel**, and deny if they cannot be shown.

### Content Security Policy

The release build's page sets:

```
default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline';
img-src 'self' data:; font-src 'self' data:; worker-src 'self';
connect-src 'self'; base-uri 'none'; object-src 'none'; form-action 'none'
```

No remote or inline scripts can run. Inline styles are allowed for the UI libraries. Dropping a file on the window does not navigate the webview.

### Limits of these controls

- Tags are guards inside Spar, not access control. `kubectl` ignores them. Use RBAC to restrict an identity.
- A shell is a real shell: what you run in it is limited by the container and your RBAC, not by the Production tag, and keystrokes are not recorded.
- The typed-name check for production delete stops mistakes. It is not a defence against a compromised webview, which knows the name. Deleting on a cluster without the Production tag is confirmed in the webview only. The native dialogs above are the controls that hold against a compromised webview.
- The audit log is a local file you can edit. If writing it fails, the action still happens and the failure goes to Spar's log.
- The production rule hides values from Spar's UI, not from the identity: RBAC still allows reading them. A Secret held in a Helm release's values is shown by the Helm view as before.
- A revealed Secret is in the webview's memory until you hide or close it, change selection or tab, or the cluster becomes read-only or production. Fetching a single Secret brings its values into the backend even while they are masked in the UI.
- When a token expires, client-go may run the credential plugin once more before Spar sees the error.

## What Spar never does

- **No telemetry, analytics or crash upload.** Crash reports stay in `~/.spar/logs`.
- **No account.**
- **No stored tokens.** Spar reads credentials from your kubeconfigs and plugins and holds them in memory while connected. It writes kubeconfig files only when you edit them.
- **No tokens, certificates, kubeconfig contents or Secret values written to logs or the audit log on purpose.** API server and parser error text is reduced before it goes into the audit log. `spar.log` additionally redacts values under keys such as token, password, secret or authorization, `Bearer` values and JWT-looking strings. That redaction is best-effort, and crash reports are not redacted.
- **No contact with a cluster without your action.**

Network traffic Spar causes: requests to the API servers you connect to, whatever your credential plugins do, chart repositories and OCI registries when you use Helm, links you choose to open in your browser, and the update check.

A chart repository or registry is contacted only when you add or update a repository, open a chart, preview, install or upgrade. Nothing refreshes in the background, and search reads the cached indexes. Charts are templates from their publisher: previewing or installing one renders it against your cluster (including `lookup` reads with your credentials) and installing runs its hooks. Install only charts you trust. Provenance signatures are not verified.

## Data on disk

`$SPAR_HOME` replaces `~/.spar`.

| Path | Contents | Permissions |
|---|---|---|
| `~/.spar/` | Spar's directory | `0700`, tightened at each start |
| `~/.spar/config.yaml` | Sources, tags, hotbar, intervals. No credentials | `0600` |
| `~/.spar/config.yaml.invalid-*` | Copy of a config that did not parse | `0600` |
| `~/.spar/audit.jsonl` (`.1` to `.5`) | Audit records, including exec commands and object names | `0600` |
| `~/.spar/kubeconfigs/*.yaml` | Contexts added by cloud discovery: server, CA certificate and the credential plugin to run. No tokens or keys | `0600`, directory `0700` |
| `~/.spar/helm/repositories.yaml` | Chart repositories, **including their passwords in plain text**, as the Helm CLI stores them. The Helm CLI's own files are never written; its registry credentials and Docker's are only read | `0600`, directory `0700` |
| `~/.spar/helm/repository/`, `content/` | Cached repository indexes and downloaded charts | inside the `0700` directory |
| `~/.spar/logs/` | `spar.log` (rotated at 10 MiB, `.1` to `.5`) and up to 10 `crash-*.log` reports with stack traces and source paths | directory `0700`, files `0600` |
| `<kubeconfig>.bak.<time>` | Previous versions of a kubeconfig you edited in Spar, newest five. **These contain its credentials** | `0600` |
| `~/Library/WebKit/dev.spar.Spar` and related | Window layout, theme, filters, open tab names (cluster, namespace, pod names). No log or shell content | macOS defaults |
| Files you save with **Download** | Log lines | `0600` |

`brew uninstall --zap --cask spar` removes `~/.spar` and the app's Library data. It does not touch kubeconfigs or their backups.

At startup Spar runs your login shell once to read `PATH` and a few cloud-tool variables (see the [user guide](user-guide.md#credential-plugins-aws-kubelogin-gke-gcloud-auth-plugin)). These values are not logged.

Cloud discovery runs your `aws`, `gcloud` and `az` only when you press a button in its dialog, directly (no shell), with validated arguments, a time limit and bounded output. Their output is not logged; error text is shown with credentials redacted.

## Update check

The check is opt-in and runs only when you ask or have turned it on. It makes one HTTPS `GET` to `https://api.github.com/repos/SeptBlast/spar/releases/latest` (the repository is fixed when the app is built).

- Sent: `Accept: application/vnd.github+json` and `User-Agent: Spar/<version>`. No account, cookies, request body or anything about your clusters. GitHub sees your IP address, as with any request.
- It follows redirects, has a 10 second limit, and uses the `HTTPS_PROXY` and `NO_PROXY` environment variables, not the macOS system proxy settings.
- Drafts and pre-releases are not reported. A development build makes the same request when asked but never reports a newer version.
- It only reports the latest version and a link to the release page on `github.com`. It downloads and installs nothing.

The answer is not cryptographically verified by Spar; verify what you download with Homebrew or `SHA256SUMS`, and macOS checks the Developer ID signature and notarization.

## Releases

Release DMGs are built in CI, signed with a Developer ID with the hardened runtime, notarized by Apple, and published with `SHA256SUMS` and an SBOM.

## Reporting vulnerabilities

Report privately through GitHub's **Security** tab, **Report a vulnerability**. Do not open a public issue. See [SECURITY.md](../SECURITY.md).

## Where this lives

For maintainers:

- Bindings, native dialog, save dialog: `internal/transport/wails/app.go`; window options: `cmd/spar/main.go`
- CSP: `web/vite.config.ts`; terminal links: `web/src/features/terminal/links.ts`, `OpenLinkDialog.tsx`; log rendering: `web/src/features/logs/LogsPane.tsx`
- Connect rules: `internal/cluster/manager.go`, `docs/adr/0008-no-implicit-cluster-contact.md`
- Guards and confirmations: `internal/core/objects.go`, `sessions.go`, `settings.go`, `guard.go`, `guardcarry.go`, `core.go`
- Secret masking and caching: `internal/core/objects.go` (`render`), `internal/cache/manager.go`
- File access and backups: `internal/cluster/kubeconfig_edit.go`
- Audit: `internal/audit/audit.go`, `internal/core/core.go` (`recordEntry`), `guard.go` (`auditError`)
- Data on disk: `internal/config/config.go`, `web/src/state/workspace.ts`, `packaging/homebrew/spar.rb.tmpl`
- Login shell: `internal/shellenv/shellenv.go`
- Diagnostic logs, crash reports and update check: the `DiagnosticsInfo` and `CheckForUpdates` bindings in `internal/transport/wails/` and the packages they call
- Releases: `scripts/release/`, `.github/workflows/ci.yml` (release stage)
