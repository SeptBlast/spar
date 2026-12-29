#!/usr/bin/env bash
# Writes THIRD_PARTY_NOTICES.txt (or $1): the licence of every Go module linked
# into the desktop app and every npm package bundled into the UI. Run from the
# repository root; needs Go and the web/ node_modules (npm ci).
set -euo pipefail

out="${1:-THIRD_PARTY_NOTICES.txt}"
GO_LICENSES="github.com/google/go-licenses/v2@v2.0.1"
NPM_LICENSES="license-checker-rseidelsohn@4.4.2"
# Licences Spar may ship. Anything else fails the build so a new licence is a
# deliberate decision, not a surprise in a release.
ALLOWED="MIT;ISC;0BSD;BSD-2-Clause;BSD-3-Clause;Apache-2.0;MPL-2.0 OR Apache-2.0"
# filepath-securejoin is partly MPL-2.0 (file-level copyleft). The Helm SDK
# needs it and Spar ships it unmodified: accepted for this module only
# (docs/adr/0009-helm-v4.md). It is still listed in the notices.
MPL_EXCEPTION="github.com/cyphar/filepath-securejoin"

module="$(go list -m)" # Spar's own packages are not third-party
tmpl="$(mktemp)"
trap 'rm -f "$tmpl"' EXIT
cat >"$tmpl" <<'EOF'
{{range .}}
================================================================================
{{.Name}} {{.Version}} ({{.LicenseName}})
{{.LicenseURL}}
================================================================================
{{.LicenseText}}
{{end}}
EOF

{
  echo "Spar bundles the third-party software listed below."
  echo "Each component is distributed under the licence that follows its name."
  echo
  echo "################################ Go modules ################################"
  go run "$GO_LICENSES" report ./cmd/spar --ignore "$module" --template "$tmpl"
  go run "$GO_LICENSES" check ./cmd/spar --ignore "$module" --ignore "$MPL_EXCEPTION" \
    --allowed_licenses=MIT,ISC,0BSD,BSD-2-Clause,BSD-3-Clause,Apache-2.0 >/dev/null
  echo
  echo "############################# npm packages (UI) ############################"
  (cd web && npx --yes "$NPM_LICENSES" --production --excludePrivatePackages \
    --onlyAllow "$ALLOWED" --plainVertical)
} >"$out"

echo "wrote $out" >&2
