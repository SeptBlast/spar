# Security policy

Spar runs with your Kubernetes credentials, so security reports are welcome and handled first.

## Reporting a vulnerability

Report privately through GitHub: the repository's **Security** tab → **Report a vulnerability**. Do not open a public issue for a vulnerability.

Include the Spar version (About Spar, or the Debug panel ⌘⇧D), your macOS version, the steps to reproduce and what an attacker gains. You will get an acknowledgement within 7 days and a fix or a decision within 90 days; the advisory is published with the fix.

## Supported versions

Only the latest release gets security fixes. Install updates with `brew upgrade --cask spar`, or download the latest DMG from the Releases page.

## Scope

In scope: anything that lets a cluster, a pod, a kubeconfig file or content shown in the UI do more than the user allowed, for example:

- running code on the user's machine, or reading or writing files outside the kubeconfig sources;
- bypassing a cluster's read-only or production guards or the confirmation dialogs;
- Secret values leaving the process unmasked without a reveal, or missing audit entries for audited actions;
- contacting a cluster or running a credential plugin without a user action (ADR 0008).

Out of scope: what the user's own Kubernetes RBAC already permits, and issues that need an attacker who already controls the user's account on the Mac.
