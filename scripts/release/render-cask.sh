#!/usr/bin/env bash
# Renders packaging/homebrew/spar.rb.tmpl for a release.
#   scripts/release/render-cask.sh <github owner> 0.1.0 <dmg sha256> > Casks/spar.rb
# The owner is the GitHub account holding the spar repository (in CI,
# github.repository_owner), so renaming the account needs no edit here.
set -euo pipefail

owner="${1:?github owner, e.g. SeptBlast}"
version="${2:?version, e.g. 0.1.0}"
sha="${3:?sha256 of the DMG}"
[[ "$owner" =~ ^[A-Za-z0-9-]+$ ]] || { echo "not a GitHub account name: $owner" >&2; exit 2; }
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "not a release version: $version" >&2; exit 2; }
[[ "$sha" =~ ^[0-9a-f]{64}$ ]] || { echo "not a sha256: $sha" >&2; exit 2; }

sed -e "s/@OWNER@/$owner/g" -e "s/@VERSION@/$version/" -e "s/@SHA256@/$sha/" \
  "$(dirname "$0")/../../packaging/homebrew/spar.rb.tmpl"
