# Spar Phase 5 — Server Mode Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** let an infra team share one deployed Spar behind Keycloak sign-in, where each person sees and does exactly what their own Kubernetes RBAC allows:
- `cmd/spar-server`: the same `core.API` over JSON-RPC on a WebSocket, the same React UI in the browser;
- OIDC sign-in (Keycloak first, any issuer);
- writes, exec, logs, port-forward, secret reveals and AI tool reads run as the user through impersonation; shared cached reads are gated by `SubjectAccessReview`;
- clusters defined by an admin, with credentials from a Kubernetes Secret, in-cluster config or a Vault path;
- hardened defaults, audit on stdout, a distroless image and a Helm chart.

**Architecture:** `core` stays transport-agnostic and single-codebase (ADR 0002). It learns one new idea, the **caller's identity**, carried in the `context.Context` every API method already takes. With no identity (desktop) everything behaves exactly as today. With an identity, `core` picks an impersonated client for user actions, asks the hub's authorizer before serving a cached read, stamps the audit entry, and asks for confirmation through a token round-trip instead of a native dialog. A new `internal/transport/ws` adapter owns connections: it authenticates, puts the identity in the context, dispatches JSON-RPC calls to `core.API` by reflection (as the Wails adapter binds it), and routes each pushed event only to the connection that owns its subscription or session.

**Tech Stack:** Go (`github.com/coreos/go-oidc/v3` Apache-2.0, `golang.org/x/oauth2` BSD-3, `github.com/coder/websocket` ISC, `github.com/hashicorp/vault/api` MPL-2.0 — check `make licences` accepts it, else call Vault's HTTP API directly), `k8s.io/api/authorization/v1` (already vendored through client-go), React 19, a distroless base image, Helm chart.

**Spec:** `docs/superpowers/specs/2026-10-19-spar-design.md` §3 (server adapter), §8.1–§8.5 (server mode and security), §9 (error codes), §10 (envtest SubjectAccessReview), §11 (Phase 5 row). ADR 0002 (one core, two adapters), ADR 0005 (impersonation + SubjectAccessReview), ADR 0008 (no implicit cluster contact — in server mode the admin's registry is the explicit action).

**Process:** unchanged from Phases 2–4.
- Each task is built tests-first; an independent review with mutation testing follows; Critical and Important findings are fixed before merge.
- One PR per task, `type(scope): subject` with a lowercase subject, every commit signed off.
- Each PR updates CHANGELOG, the HLD and the user or admin guide for visible behaviour.

## Global Constraints

- **Desktop is unchanged.** Every desktop test passes untouched; a context with no identity takes exactly today's code paths. macOS desktop remains the only desktop target.
- **`core.API` is only added to** (spec §11); struct fields and error codes are additive. No HTTP, WebSocket or OIDC types in `internal/core` (ADR 0002).
- **Kubernetes RBAC is the only authorisation** (ADR 0005). Spar adds no roles or policy of its own, except the admin's per-group switch for node shell (§8.4).
- **Never cross users.** An event, session, port-forward, preview, AI thread or confirmation belongs to the identity and connection that created it; another user gets `not_found`.
- **No credentials in logs or audit:** OIDC tokens, session cookies, Vault tokens, cluster credentials, AI keys.
- **One replica in Phase 5.** Sessions, subscriptions and confirmations live in memory; the chart fixes `replicas: 1` and the admin guide says so.
- Server binary targets `linux/amd64` and `linux/arm64`; Go toolchain `go1.27.5`.
- Checks before each PR: `make lint`, `make test`, `make spell`, `make test-envtest`; web: lint, `tsc -b`, vitest, build; Sonar ≥ 80 % on new code.

## Decisions

| Item | Decision |
|---|---|
| Identity | `core.Identity{User string; Groups []string}`; `core.WithIdentity(ctx, id)` / `core.IdentityFrom(ctx)`. Set only by the ws adapter after authentication. |
| Sign-in | OIDC authorization code with PKCE, one configured issuer (Keycloak first). Claims: `email` is the user (configurable claim), `groups` the groups (configurable claim). **Trusted-proxy mode is not in Phase 5.** |
| Browser session | Server-side session store in memory, keyed by a random 32-byte ID in a cookie: `HttpOnly`, `Secure`, `SameSite=Strict`, `Path=/`. Idle timeout 8 h, absolute 24 h, or the ID token's expiry if sooner. Logout deletes it and redirects to the issuer's end-session endpoint when it has one. |
| WebSocket | `GET /ws`: the `Origin` must equal the configured public URL; the first message must carry the CSRF token the page received at load (`/api/session`), compared in constant time. JSON-RPC 2.0: `{id, method, params}` with `method` a `core.API` method name and `params` its arguments after `ctx`; results and errors as JSON, errors carrying the `apierr` code. Pushes are JSON-RPC notifications `{method: "event", params: Event}`. |
| Event routing | The adapter records the owner connection of every ID a call returns (subscription, session, forward, AI preview/thread). An event with a `subId` or `sessionId` goes only to its owner; cluster-wide events (cluster state, config reload) go to every connection. A connection closing closes what it owns. |
| User clients | `cluster.Conn.Impersonate(id Identity) (*Conn, error)`: a copy of the REST config with `Impersonate: {UserName, Groups}`, cached per (cluster, user, sorted groups) in an LRU of 256 with a 15-minute idle expiry. Used for every write, delete, exec, attach, logs, port-forward, secret reveal, Helm action, drain, debug container, node shell, AI evidence and AI tool read. |
| Shared cached reads | The hub gets a `stream.Authorizer`. Before `Subscribe` / `SubscribeObject` serves, it runs `SubjectAccessReview` (`list` and `watch`, the GVR, each namespace asked for) as Spar's service account on the user's behalf; results cached 60 s per (user, groups, cluster, GVR, namespace). Cluster-wide allowed → serve; some namespaces → serve only those, and all-namespace queries become those; none → `forbidden` with the missing verb. A cached answer never outlives 60 s. |
| Confirmations | New error code `confirm_required` with `Confirm{Token, Title, Message}`. In server mode `core.confirm` returns it unless the context carries a token that the server issued for this user, this method and a hash of these arguments and this message, within 2 minutes, and not used before. The UI shows the title and message and repeats the call with the token. Desktop keeps the native dialog. |
| Settings | In server mode the admin's config file is the source. `SaveSettings`, `SetClusterTags`, kubeconfig editing, cloud discovery, metrics and AI key writes return `forbidden` "Set by the administrator". `GetSettings` returns it without secrets. Theme, text size, hotbar and layout are kept per user in the browser's `localStorage`. |
| Cluster registry | `server.clusters: [{name, source: secret | incluster | vault, secretRef?: {namespace, name, key}, vaultPath?, tags?}]`. A Secret or Vault value is a kubeconfig with one context. Vault uses Kubernetes auth (`server.vault: {address, role, mount}`), KV v2; the Vault token stays in memory. Clusters connect at server start (the admin's config is the explicit action, ADR 0008 as amended by ADR 0012) and reconnect with the existing backoff. Users never upload kubeconfigs. |
| Node shell | Off unless the user is in one of `server.nodeShellGroups`. |
| Port-forward | No local listener in server mode. A forward gets a path `/pf/{id}/`, proxied over HTTP (and WebSocket upgrades) only for the session that created it; another session gets 404. |
| AI | Keys from files named in the config (`ai.providers[].keyFile`, mounted from a Secret); the Keychain is not used. Per-user rate limit: 30 model requests per 10 minutes (configurable), refused with `unavailable` "AI request limit reached; try again in N minutes". |
| Audit | JSON lines on stdout, one per entry, with `user` = the identity and `groups`; the same `audit.Entry` fields as desktop. |
| HTTP hardening | Static assets embedded; `Content-Security-Policy: default-src 'self'; connect-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`. Read and write timeouts on the HTTP server; WebSocket message limit 4 MiB. |
| Packaging | Multi-arch distroless image `ghcr.io/septblast/spar-server`, non-root, read-only root filesystem. Helm chart `charts/spar-server`: Deployment (1 replica), Service, optional Ingress, ConfigMap (config), Secret references (OIDC client secret, AI keys), ServiceAccount, and the **privileged** ClusterRole (`get/list/watch` on everything cached, `impersonate` on users and groups, `create` on `subjectaccessreviews`) documented as such. |

## Tasks and order

| # | Task | Depends on |
|---|---|---|
| S0 | Identity in context, audit identity, confirmation tokens, server-mode settings guard | — |
| S1 | Impersonated clients for user actions | S0 |
| S2 | SubjectAccessReview gate on cached reads | S0 |
| S3 | Server cluster registry: Secret, in-cluster, Vault | — |
| S4 | `internal/transport/ws` + `cmd/spar-server`: JSON-RPC, routing, static assets, port-forward paths | S0 |
| S5 | OIDC sign-in and sessions | S4 |
| S6 | Web: WebSocket transport and server-mode UI | S4 |
| S7 | Server hardening: node-shell groups, AI keys from files and rate limit, audit on stdout, CSP | S1, S4 |
| S8 | Image, Helm chart, kind e2e of the deployed server | S3, S5, S6, S7 |
| S9 | Phase 5 acceptance run and ADR 0012 | S8 |

S1, S2, S3 and S4 can run in parallel after S0. S5, S6 and S7 can run in parallel after S4.

## Review Focus

1. **Cross-user leakage:** two users on one server subscribed to the same GVR, one allowed cluster-wide and one in one namespace; the second never receives rows, events, resyncs or counts from other namespaces, including after their RBAC changes within the 60 s cache and after a reconnect. A guessed subscription, session, forward, preview or confirmation ID of another user gives `not_found`. Tests in S2, S4.
2. **Impersonation everywhere it must be:** every mutating `core.API` method, plus exec, logs, port-forward, reveal, Helm and AI reads, reaches the API server with `Impersonate-User` set in server mode; a user without RBAC gets the API server's 403, not Spar's service-account permission. A table test mirrors `readonly_acceptance_test.go`. Test in S1.
3. **CSRF and Origin:** a WebSocket from another origin, without the CSRF token, with a token from another session, or with a stale cookie is refused before any `core` call. Test in S4/S5.
4. **Confirmation tokens:** a token replayed, used by another user, used for another method or other arguments, or older than 2 minutes is refused; a confirmation shows exactly what the desktop dialog would. Test in S0.
5. **Secrets never logged:** OIDC tokens, session IDs, CSRF tokens, Vault tokens, kubeconfig credentials and AI keys appear in no log line, audit entry or error message, including on failure paths. Test in S3, S5, S7.

---

### Task S0: identity, audit, confirmations, settings guard

**Files:**
- Create: `internal/core/identity.go` (+ test), `internal/core/confirm_token.go` (+ test)
- Modify: `internal/core/guard.go` (`confirm` takes `ctx`), every `c.confirm(` caller, `internal/core/core.go` (audit user), `internal/core/settings.go` and the other admin-only writes, `internal/apierr` (`ConfirmRequired` code, `Confirm` field), `web/src/transport/transport.ts` (`ERROR_CODES`)

**Interfaces:**
- Produces:
  ```go
  type Identity struct{ User string; Groups []string }
  func WithIdentity(ctx context.Context, id Identity) context.Context
  func IdentityFrom(ctx context.Context) (Identity, bool)
  func WithConfirmToken(ctx context.Context, token string) context.Context
  type Mode int // ModeDesktop (zero) | ModeServer
  // Deps gains: Mode Mode; ConfirmTTL time.Duration (0 = 2m)
  ```
  `apierr.ConfirmRequired Code = "confirm_required"`; `apierr.Error` gains `Confirm *Confirmation \`json:"confirm,omitempty"\`` with `Token, Title, Message string`.

- [ ] **Step 1: Write the failing tests**
  - `TestIdentity_AuditUser`: in server mode an action under `WithIdentity(ctx, {User: "ana@x", Groups: ["ops"]})` writes an entry with `User: "ana@x"`; desktop still writes `audit.CurrentUser()`.
  - `TestConfirm_ServerTokenRoundTrip` (Review Focus 4): a guarded action (scale to zero in production) returns `confirm_required` with the desktop dialog's title and message and does nothing; repeating it with that token succeeds once; a second use, another user, another method, other arguments, or after the TTL → `confirm_required` again and nothing happens.
  - `TestConfirm_DesktopUnchanged`: desktop still calls the native confirmer and never returns `confirm_required`.
  - `TestServerMode_AdminOnlyWrites`: in server mode `SaveSettings`, `SetClusterTags`, `SetHotbar`, `WriteKubeconfig`, `CloudDiscover`, `CloudAdd`, `SaveForward`, `SetMetricsSecret` and `SetAIKey` return `forbidden` "Set by the administrator" and change nothing; `GetSettings` omits secrets.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.** Tokens are 32 random bytes, stored hashed with (user, method, SHA-256 of the JSON arguments, title, message, expiry, used); the adapter supplies the method name and arguments through the context (`WithCall(ctx, method, args)`), so `core` needs no reflection.
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(core): caller identity, confirmation tokens and admin-only settings for server mode`.

### Task S1: impersonated clients

**Files:**
- Create: `internal/cluster/impersonate.go` (+ test), `internal/core/server_impersonation_test.go`
- Modify: `internal/core` call sites that reach a cluster for a user action (`conn` → `userConn`)

**Interfaces:**
- Consumes: `IdentityFrom` (S0).
- Produces: `func (c *Conn) Impersonate(id Identity) (*Conn, error)`; `func (c *Core) userConn(ctx, clusterID) (*cluster.Conn, error)` — desktop returns `conn`, server returns the impersonated copy.

- [ ] **Step 1: Write the failing tests**
  - `TestImpersonate_Headers`: requests from the returned clients carry `Impersonate-User` and one `Impersonate-Group` per group; the original `Conn` is unchanged.
  - `TestImpersonate_Cache`: the same (cluster, user, groups) returns the same clients; different groups or another user do not; entries expire after the idle time and the cache holds at most 256.
  - `TestServer_EveryUserActionImpersonates` (Review Focus 2): a table over every mutating `core.API` method (the list `readonly_acceptance_test.go` already keeps) plus exec, logs, multi-logs, port-forward, reveal, Helm install/upgrade/rollback/uninstall, drain, debug, node shell, AI evidence and AI tools: each request reaching the fake API server in server mode carries the impersonation headers. A new mutating method without an entry fails the test.
  - envtest `TestEnvtestImpersonationRBAC`: a user bound only to `view` in one namespace can read there and gets the API server's 403 on a write and on another namespace, though Spar's service account could do both.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the checks, including `make test-envtest`.**
- [ ] **Step 5: Commit** `feat(server): run user actions as the user through impersonation`.

### Task S2: SubjectAccessReview gate on cached reads

**Files:**
- Create: `internal/stream/authorize.go` (+ test), `internal/cluster/sar.go` (+ test)
- Modify: `internal/stream/hub.go` (`Subscribe`, `SubscribeObject`, all-namespace queries), `internal/core` (AI Ask list reads go through the same check)

**Interfaces:**
- Produces:
  ```go
  type Authorizer interface {
      // Namespaces returns nil, true for cluster-wide; a list for those namespaces; nil, false for none.
      Namespaces(ctx context.Context, cluster string, gvr schema.GroupVersionResource, asked []string) ([]string, bool, error)
  }
  ```
  `stream.Hub` takes an optional `Authorizer`; nil (desktop) allows everything as today.

- [ ] **Step 1: Write the failing tests**
  - `TestAuthorize_ClusterWide` / `_SomeNamespaces` / `_None`: serve all; serve only the allowed namespaces (an all-namespace query becomes those); `forbidden` naming `list` or `watch` and the resource.
  - `TestAuthorize_Cache60s`: a second check within 60 s makes no SAR call; after 60 s it asks again; the key includes user, groups, cluster, GVR and namespace.
  - `TestHub_NoCrossUserRows` (Review Focus 1): two subscribers on one informer, user A cluster-wide and user B in `team-b`; B receives no row, delta, count or resync from other namespaces, also after A's subscription triggers a resync.
  - envtest `TestEnvtestSARFiltering`: real `SubjectAccessReview` against kube-apiserver with two RoleBindings.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.** The SAR runs as Spar's service account with `spec.user` and `spec.groups` set; `list` and `watch` are both required.
- [ ] **Step 4: Run the checks, including `make test-envtest`.**
- [ ] **Step 5: Commit** `feat(server): gate shared cached reads with SubjectAccessReview`.

### Task S3: server cluster registry

**Files:**
- Create: `internal/cluster/registry.go` (+ test), `internal/cluster/vault.go` (+ test), `internal/config/server.go` (+ test)
- Modify: `internal/cluster/manager.go` (in-memory kubeconfig sources)

**Interfaces:**
- Produces: `config.Server{PublicURL string; OIDC OIDC; Clusters []ServerCluster; Vault *Vault; NodeShellGroups []string; AIRate RateLimit}`; `cluster.NewRegistry(ctx, cfg config.Server, kube kubernetes.Interface) ([]Source, error)`; `Manager` accepts `Source{Name string; Kubeconfig []byte}` alongside file paths.

- [ ] **Step 1: Write the failing tests**
  - `TestRegistry_Secret`: a Secret key holding a one-context kubeconfig becomes a cluster named as configured; a kubeconfig with 0 or 2+ contexts is refused with the cluster's name and no credential in the message.
  - `TestRegistry_InCluster`: `source: incluster` uses the pod's service account.
  - `TestRegistry_Vault`: against a fake Vault HTTP server, Kubernetes auth logs in with the pod's token and role, reads KV v2 at the path, and the Vault token is in no log line or error (Review Focus 5); a 403 from Vault marks that cluster failed and the others load.
  - `TestServerConfig_Validate`: unknown source, missing `publicURL` or OIDC issuer, duplicate names → a clear error at start.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.** Use Vault's HTTP API directly if `hashicorp/vault/api` fails `make licences`.
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(server): admin-defined clusters from secrets, in-cluster config and vault`.

### Task S4: WebSocket adapter and `cmd/spar-server`

**Files:**
- Create: `internal/transport/ws/{server.go,rpc.go,routing.go,forward.go}` (+ tests), `cmd/spar-server/main.go`
- Modify: `internal/forward` (path mode: no listener), the Wails parity test (shared method list)

**Interfaces:**
- Consumes: `core.API`, `WithIdentity`, `WithCall`, `WithConfirmToken` (S0).
- Produces: `ws.New(api core.API, auth Authenticator, opts Options) http.Handler` with `Authenticator` = `func(r *http.Request) (core.Identity, csrf string, ok bool)` (S5 implements it; tests use a fake). Routes: `/ws`, `/api/session`, `/pf/{id}/…`, static assets.

- [ ] **Step 1: Write the failing tests**
  - `TestRPC_EveryMethod`: every `core.API` method is callable by name with its JSON arguments; an unknown method, wrong arity or bad JSON → `invalid`; the list matches the Wails adapter's (one parity test for both).
  - `TestRPC_OriginAndCSRF` (Review Focus 3): wrong `Origin`, missing or wrong CSRF token, or no authenticated identity → closed before any `core` call.
  - `TestRouting_OwnerOnly` (Review Focus 1): two connections; events for A's subscription and session reach only A; cluster-state reaches both; B calling `Unsubscribe`/`CloseSession`/`StopPortForward` on A's IDs gets `not_found` and A's keeps running; closing A closes everything A owns.
  - `TestForward_PathBoundToSession`: `/pf/{id}/` proxies for the creating session and returns 404 for another session or a logged-out one; WebSocket upgrades through it work.
  - `TestRPC_MessageLimits`: a message over 4 MiB closes the connection.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** with `github.com/coder/websocket`; `cmd/spar-server` reads the config file, builds `core` in `ModeServer` with the registry (S3), and serves on the configured address.
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(server): json-rpc over websocket and the spar-server binary`.

### Task S5: OIDC sign-in and sessions

**Files:**
- Create: `internal/transport/ws/auth/{oidc.go,session.go}` (+ tests)

**Interfaces:**
- Consumes: `Authenticator` (S4).
- Produces: `auth.New(ctx, cfg config.OIDC, publicURL string) (*Auth, error)`; `(*Auth).Routes()` for `/auth/login`, `/auth/callback`, `/auth/logout`; `(*Auth).Authenticate` satisfies S4.

- [ ] **Step 1: Write the failing tests** (a fake issuer in the test: discovery, JWKS, token endpoint)
  - `TestOIDC_LoginFlow`: login redirects with `state`, `nonce` and PKCE; the callback checks all three, verifies the ID token (issuer, audience, expiry, signature), and sets the cookie with `HttpOnly`, `Secure`, `SameSite=Strict`.
  - `TestOIDC_Claims`: the user comes from the configured claim (default `email`), groups from the groups claim; a token without the user claim is refused.
  - `TestSession_Expiry`: idle 8 h, absolute 24 h, or the token's expiry if sooner; logout deletes the session and redirects to the issuer's end-session endpoint.
  - `TestAuth_NoSecretsLogged` (Review Focus 5): on success and every failure path, no log line or error contains the code, tokens, session ID or client secret.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(server): oidc sign-in and browser sessions`.

### Task S6: web transport and server-mode UI

**Files:**
- Create: `web/src/transport/ws.ts` (+ test), `web/src/features/confirm/ConfirmDialog.tsx` (+ test)
- Modify: `web/src/transport/index.ts` (pick Wails, else WebSocket when `/api/session` answers), Settings (read-only in server mode), hotbar/theme persistence (`localStorage` in server mode), port-forward links (`/pf/{id}/`), sign-out in the header

- [ ] **Step 1: Write the failing tests**
  - `ws transport`: calls map to JSON-RPC and back; `apierr` codes decode; pushes reach subscribers; a dropped socket reconnects with backoff and re-subscribes; `auth_expired` or a 401 from `/api/session` sends the page to `/auth/login`.
  - `ConfirmDialog`: a `confirm_required` error shows its title and message; Confirm repeats the call with the token; Cancel does nothing.
  - Server-mode Settings shows admin-set values read-only with "Set by the administrator", and theme and hotbar changes persist in `localStorage`.
  - A port-forward in server mode shows and opens `/pf/{id}/`.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(web): websocket transport and server-mode ui`.

### Task S7: server hardening

**Files:**
- Modify: `internal/core` (node shell group check, AI key source and rate limit), `internal/audit` (stdout writer with groups), `internal/transport/ws` (security headers), `internal/config`

- [ ] **Step 1: Write the failing tests**
  - `TestServer_NodeShellGroups`: node shell is `forbidden` unless the identity is in `server.nodeShellGroups`.
  - `TestServer_AIKeyFiles`: keys are read from `keyFile`; the Keychain is never touched; a missing file says which provider, not the path contents.
  - `TestServer_AIRateLimit`: the 31st model request in 10 minutes for one user is refused with the time to wait; another user is unaffected.
  - `TestAudit_Stdout`: one JSON line per entry with `user` and `groups`.
  - `TestHeaders`: the CSP and other headers from Decisions on every HTTP response.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run the checks.**
- [ ] **Step 5: Commit** `feat(server): hardened defaults for node shell, ai, audit and http`.

### Task S8: image, chart and deployed e2e

**Files:**
- Create: `build/server/Dockerfile`, `charts/spar-server/**`, `test/e2e/server_test.go`, `docs/admin-guide.md`
- Modify: `.github/workflows/ci.yml` (image build and scan, chart lint, the server e2e in the existing kind job), `scripts/release` (push the image and chart on tags, cosign-signed)

- [ ] **Step 1: Write the failing tests**
  - `helm lint` and `helm template` with defaults and with Ingress, Vault and AI keys; `replicas` is 1; the ClusterRole has exactly the verbs in Decisions.
  - kind e2e `TestE2EServer`: install the chart with a test OIDC issuer deployed in the cluster; two users with different RoleBindings sign in; user A lists Pods everywhere, user B only in `team-b`; B's scale in another namespace gets 403; a production scale-to-zero needs the confirmation token; the audit lines on the pod's stdout name each user.
- [ ] **Step 2: Run them and confirm they fail.**
- [ ] **Step 3: Implement** the multi-arch distroless image (non-root, read-only root filesystem) and the chart; write the admin guide (install, OIDC client, the privileged ClusterRole, Vault role, single replica).
- [ ] **Step 4: Run the checks and the CI e2e.**
- [ ] **Step 5: Commit** `feat(server): container image, helm chart and admin guide`.

### Task S9: acceptance and ADR

**Files:**
- Create: `docs/progress/phase-5-acceptance.md`, `docs/adr/0012-server-mode-transport-sessions.md`

- [ ] **Step 1:** Write ADR 0012: JSON-RPC over one WebSocket, owner routing, in-memory sessions and one replica, confirmation tokens, the registry connecting at start as the admin's explicit action (amending ADR 0008 for server mode).
- [ ] **Step 2:** Deploy the chart to a test cluster with Keycloak; walk Review Focus 1–5 with two real users and record each result.
- [ ] **Step 3:** Fix what fails, each with a failing-first test.
- [ ] **Step 4: Commit** `docs(server): phase 5 acceptance and adr 0012`.

## Not in Phase 5

- Trusted-proxy sign-in (Cloudflare Access, oauth2-proxy): deferred by decision.
- More than one replica (shared session store, sticky routing).
- Persisted AI threads, per-user AI provider choice beyond the admin's list.
- Linux and Windows desktop builds (Phase 6).
