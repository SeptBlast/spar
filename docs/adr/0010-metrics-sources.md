# 0010: Metrics sources

- **Status:** Accepted, 2026-12-31 (task M2).

## Context
Phase 3 (spec §5.6) charts usage from a cluster's Prometheus or Mimir. Spar runs with the user's cluster credentials, never contacts anything without a user action (ADR 0008) and never stores secrets in its configuration. A metrics endpoint is a second server with its own credentials, and its address can be edited from the webview.

## Decision
1. **Spar stores no metrics** and, in Phase 3, sends only **fixed PromQL templates**, with label values escaped by one function. Free-form PromQL waits for Phase 4.
2. **Source per cluster** (`clusters.<id>.metrics`): `auto` (default), `service` (a Service reached through the API server's service proxy with the user's kube credentials), `url` (direct) or `off`. The `X-Scope-OrgID` tenant works in every mode; basic and bearer authentication only for `url`, since the API server consumes `Authorization` on the proxy path.
3. **Detection** (`auto`), once per connection, lists Services cluster-wide, or in the context's namespace when that is refused. Finding nothing, or being refused, is asked again after 5 minutes. The first of these rules that matches decides: `operated-prometheus=true` (port `web`), `app.kubernetes.io/name=prometheus`, `app=prometheus,component=server`. Exactly one match is used; with several the user chooses.
4. **Direct URLs** are `https://`, or `http://` only to `127.0.0.1` and `localhost`. A CA file must be under the home directory, symlinks followed. There is no skip-verify. Redirects are not followed, in either mode: they would carry credentials elsewhere.
5. **Credentials** are generic passwords in the macOS Keychain (service `dev.spar.metrics`, account: the config cluster key), written through the Security framework (`github.com/keybase/go-keychain`, cgo, MIT) so that they never appear in a process's arguments. They are never returned to the UI, logged or audited. Each is stored with the origin (scheme and host) of the URL it was entered for and is sent nowhere else, so changing the URL means entering it again. A cluster ID can move to another context when kubeconfigs change, so storing or deleting one also names the file, context and origin it was meant for, and is refused (`conflict`) if the ID no longer matches them.
6. **A refusing metrics endpoint is not an expired cluster.** A 401, 403 or "no org id" is `forbidden`. On the service proxy, a 401 is turned into a 403 below client-go's credential transports, which would otherwise run the user's exec or auth-provider plugin again. A plugin that itself fails still marks the cluster `auth_expired`. Reply bodies are not repeated in errors, apart from the API server's own refusal of the service proxy, clipped.
7. **Limits per query:** 15 s, 8 MiB, 50 series (the rest dropped and the result marked truncated). The instant queries that join every GPU of a cluster keep every series; the 8 MiB and 15 s bounds still apply.
8. **Cost** (task M5) is priced from requests, not usage, with prices from `config.yaml`: it needs no metrics source.

## Consequences
- The Keychain item of a renamed or deleted context stays until removed in Keychain Access.
- A proxied 401 carrying an API server `Status` may be the user's expired credential or a reply forged by the proxied service. Spar checks with one direct `SelfSubjectReview`: only if that is refused too is the cluster `auth_expired` (and, as on any direct 401, client-go may run the plugin once). A forged reply reads as Prometheus rejecting the credentials; an accepted check is reused for 60 s on that connection, a refused one never. If the check itself fails otherwise (a 500, a timeout), Spar says it could not confirm who refused the request.
- Namespace-limited users are detected for in one namespace only; they can name any Service in Settings.
- Builds without cgo, or not for macOS, cannot store a secret.
