#!/bin/sh
# Starts `wails dev` for the Playwright smoke test with an isolated Spar
# home whose only kubeconfig source is the kind cluster (never the user's
# own clusters or ~/.spar).
#
# wails dev starts the app and Vite as children. Playwright only signals
# this script, so it runs them in their own process group and stops the
# whole group on exit; otherwise they keep running and hold the output
# pipe open, and the test command never returns.
set -eu
cluster="${SPAR_E2E_KIND:-spar-e2e}"
home="$(mktemp -d)"
trap 'rm -rf "$home"' EXIT
if ! kind get kubeconfig --name "$cluster" >"$home/kind.kubeconfig"; then
  echo "kind cluster \"$cluster\" not found: run kind create cluster --config test/e2e/kind.yaml" >&2
  exit 1
fi
chmod 600 "$home/kind.kubeconfig"
printf 'kubeconfigs:\n  - %s\n' "$home/kind.kubeconfig" >"$home/config.yaml"
export SPAR_HOME="$home"
cd "$(dirname "$0")/../.."

set -m # job control: the background job gets its own process group
make dev &
pid=$!
stop() {
  trap - INT TERM EXIT
  kill -TERM -- "-$pid" 2>/dev/null || true
  sleep 2
  kill -KILL -- "-$pid" 2>/dev/null || true
  rm -rf "$home"
}
trap 'stop; exit 0' INT TERM
trap stop EXIT
wait "$pid"
