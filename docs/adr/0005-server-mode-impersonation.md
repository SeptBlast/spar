# 0005: Server mode authorises through Kubernetes impersonation + SubjectAccessReview

- **Status:** Accepted, 2026-10-19

## Context
In server mode many users share one Spar instance and one informer cache, which runs as Spar's service account. Spar must never show or do more than each user's own RBAC allows.

## Decision
- Users authenticate with OIDC (Keycloak), or through a trusted proxy (Cloudflare Access, oauth2-proxy).
- Writes, exec, logs, port-forward and secret reveals use an impersonated client: `Impersonate-User` is the email, `Impersonate-Group` the OIDC groups.
- Before serving a cached read, the hub runs a `SubjectAccessReview` (list + watch per GVR and namespace), cached for 60s. It serves cluster-wide, filters to the allowed namespaces, or returns 403.
- Clusters are defined by an admin, with credentials from Secrets, in-cluster config or Vault. Users never upload kubeconfigs.

## Consequences
- Kubernetes RBAC stays the only source of authorisation; Spar adds no policy language of its own.
- Spar's service account needs broad `list/watch` plus `impersonate`. It's privileged and documented as such.
- Node shell is off by default in server mode.
