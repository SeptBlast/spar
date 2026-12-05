# 0008: Spar never contacts a cluster without a user action

- **Status:** Accepted, 2026-10-20. Ruled by the controller during Task 28 and extended in Task 28b; recorded in spec §6.3.

## Context
Many kubeconfig contexts get their credentials from an exec or auth-provider plugin: `aws eks get-token`, `kubelogin`, and SSO plugins that open a browser login. client-go runs these plugins synchronously whenever it builds or refreshes credentials.

During the Task 28 `make dev` check, the user made one connect. The backend nevertheless connected three more clusters, and the Nebius context's exec plugin opened an `auth.nebius.com` browser login that nobody had asked for. The review found two causes:

1. **Implicit connects.** `core.conn` called `cluster.Manager.Connect` on any cluster-scoped API call (`Subscribe`, `Get`, `ListResourceTypes`, …). A focused or restored pane, or any background view, could therefore dial a cluster and run its plugin.
2. **Background retries.** A failed connect scheduled exponential-backoff retries, so a context with an SSO plugin re-ran that plugin, and re-opened the browser, on a timer.

A related gap remained after the fix: when a token expired mid-session, the informers' reflectors kept re-listing, and client-go re-ran the plugin each time, with nothing moving the cluster out of `ready`.

Interactive SSO flows and production clusters make any unattended contact unsafe: surprise browser prompts, audit noise on the cluster, and connections the user did not choose.

## Decision
1. **Explicit actions only.** Spar connects to a cluster, and so runs its credential plugin, only after a user action: clicking or expanding the cluster in the catalog tree, a hotbar click or the ⌥⌘1–9 chord, or a Connect / Retry button.
   - `core.ConnectCluster` is the only `core.API` method that dials. Every other method uses `core.conn`, which calls the non-blocking `Manager.Get` and returns `unreachable` "cluster is not connected; connect it first".
   - `core.Bootstrap` connects nothing.
   - The UI calls cluster-scoped methods only while `isUsable` (the cluster is live and `ready` or `degraded`); panes move to a cluster only on an explicit activation.
2. **No background retry for exec or auth-provider contexts.** A background retry runs only when all three hold: the state is `unreachable`, the cluster was `ready` earlier in this process, and the context does not use an exec or auth-provider plugin. A first connect that fails is never retried. For a plugin context, a dial that hits the 5 s bound is classified `auth_expired`, not `unreachable`.
3. **On a 401, mark `auth_expired` and stop informers.** When an informer's LIST or WATCH fails with a 401, or with an exec plugin error, the cache stops every informer built on that connection, and `cluster.Manager.MarkAuthExpired` drops the connection, sets `auth_expired` and runs the disconnect hooks. The hooks send a terminal `error` to each subscription on that cluster and release its CRD watch and metrics cache. A 403 stays a per-resource `forbidden`; it does not stop the cluster.
4. **Stale-connection guard.** `MarkAuthExpired`, `cache.StopCluster` and `Hub.DropCluster` all take the `*cluster.Conn` that failed and act only if it is still the current connection, compared under the manager lock. A late 401 from before a reconnect cannot expire the new connection.
5. **Restored panes show Connect.** A pane whose cluster is not usable shows a placeholder with the last error and a **Connect** button instead of connecting.

## Consequences
- **One extra click.** After an app restart, and after credentials expire, the user clicks Connect before the cluster loads. A cluster that drops on a network error is retried in the background only if it uses token or certificate credentials and was connected earlier in the session.
- **Residual: one plugin run per 401.** client-go's exec authenticator re-runs the plugin once inside `RoundTrip` when a request returns 401, before Spar sees the error. At the moment a token expires the plugin can therefore run once without a click (for an SSO plugin, one browser prompt). Preventing it would mean forking client-go's exec authenticator. Spar prevents every later run, because the informers on that connection stop immediately and nothing reconnects until the user does.
- `MarkDegraded` is still unused, so RBAC problems show per view as `forbidden`, not as a cluster state.
- Pane persistence arrives with Task 22. Until then "restored panes" means panes whose cluster dropped or was never connected in the session; the placeholder already covers both.
- Tests guard the rule: `TestClusterCallsNeverDialImplicitly`, `TestFirstConnectFailureIsNotRetried`, `TestExecAuthContextIsNeverRetried`, `TestUnauthorizedWatchErrorMarksAuthExpiredAndStopsInformers`, `TestStaleConnAuthErrorLeavesReconnectedClusterAlone`, the UI `connectGate` tests, and the envtest `TestEnvtestRevokedCredentialsMarkAuthExpired`.
