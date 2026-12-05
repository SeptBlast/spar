#!/bin/sh
# Starts `wails dev` for the Playwright smoke test with an isolated Spar
# home whose only kubeconfig source is the kind cluster (never the user's
# own clusters or ~/.spar).
set -eu
cluster="${SPAR_E2E_KIND:-spar-e2e}"
home="$(mktemp -d)"
kind get kubeconfig --name "$cluster" >"$home/kind.kubeconfig"
chmod 600 "$home/kind.kubeconfig"
printf 'kubeconfigs:\n  - %s\n' "$home/kind.kubeconfig" >"$home/config.yaml"
export SPAR_HOME="$home"
cd "$(dirname "$0")/../.."
exec make dev
