#!/usr/bin/env bash
# Builds the universal macOS app and DMG into dist/, and, when SIGN=1, signs
# them with a Developer ID, notarizes them and staples the tickets.
#
#   VERSION=0.1.0 scripts/release/macos.sh            # unsigned (local check)
#   VERSION=0.1.0 SIGN=1 SIGN_IDENTITY="Developer ID Application: … (TEAMID)" \
#     APPLE_API_KEY_PATH=key.p8 APPLE_API_KEY_ID=… APPLE_API_ISSUER_ID=… \
#     scripts/release/macos.sh
#
# Run from the repository root on macOS with Go, Node, npm and the Wails CLI.
set -euo pipefail

: "${VERSION:?VERSION is required, e.g. 0.1.0 (no leading v)}"
SIGN="${SIGN:-0}"
WAILS="${WAILS:-$(command -v wails || echo "$(go env GOPATH)/bin/wails")}"

if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "VERSION must be semver without a leading v, got: $VERSION" >&2
  exit 2
fi
if [[ "$SIGN" == 1 ]]; then
  : "${SIGN_IDENTITY:?SIGN_IDENTITY is required when SIGN=1}"
  : "${APPLE_API_KEY_PATH:?APPLE_API_KEY_PATH is required when SIGN=1}"
  : "${APPLE_API_KEY_ID:?APPLE_API_KEY_ID is required when SIGN=1}"
  : "${APPLE_API_ISSUER_ID:?APPLE_API_ISSUER_ID is required when SIGN=1}"
fi

root="$(pwd)"
dist="$root/dist"
app="$root/cmd/spar/build/bin/Spar.app"
dmg="$dist/Spar-$VERSION-universal.dmg"
rm -rf "$dist"
mkdir -p "$dist"

# CFBundleVersion must be numeric (1.2.3), so a pre-release suffix stays only
# in buildinfo.Version, which About and Debug show.
bundle_version="${VERSION%%-*}"
wails_json="$root/cmd/spar/wails.json"
cp "$wails_json" "$dist/wails.json.orig"
trap 'cp "$dist/wails.json.orig" "$wails_json"; rm -f "$dist/wails.json.orig"' EXIT
jq --arg v "$bundle_version" '.info.productVersion = $v' "$dist/wails.json.orig" >"$wails_json"

echo "==> Building Spar $VERSION (darwin/universal)"
# Go 1.27 needs macOS 13; keep the cgo (WebKit) objects on the same floor.
export MACOSX_DEPLOYMENT_TARGET=13.0
module="$(go list -m)"
# Update checks look at this repository's releases (a fork's CI sets it).
REPO="${GITHUB_REPOSITORY:-$(cut -d/ -f2,3 <<<"$module")}"
(cd cmd/spar && "$WAILS" build -clean -trimpath -platform darwin/universal \
  -ldflags "-s -w -X $module/internal/buildinfo.Version=$VERSION -X $module/internal/buildinfo.Repo=$REPO")

echo "==> Bundling licences"
res="$app/Contents/Resources"
cp LICENSE NOTICE "$res/"
scripts/third-party-notices.sh "$res/THIRD_PARTY_NOTICES.txt"
cp "$res/THIRD_PARTY_NOTICES.txt" "$dist/"

notarize() { # file
  local out id status
  echo "==> Notarizing $(basename "$1")"
  out="$(xcrun notarytool submit "$1" --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY_ID" \
    --issuer "$APPLE_API_ISSUER_ID" --wait --timeout 45m --output-format json)"
  id="$(jq -r .id <<<"$out")"
  status="$(jq -r .status <<<"$out")"
  if [[ "$status" != "Accepted" ]]; then
    echo "notarization $id: $status" >&2
    xcrun notarytool log "$id" --key "$APPLE_API_KEY_PATH" --key-id "$APPLE_API_KEY_ID" \
      --issuer "$APPLE_API_ISSUER_ID" >&2 || true
    exit 1
  fi
}

if [[ "$SIGN" == 1 ]]; then
  echo "==> Signing Spar.app"
  # Wails ad-hoc signs the bundle; replace that with the Developer ID and the
  # hardened runtime that notarization requires.
  codesign --force --options runtime --timestamp --sign "$SIGN_IDENTITY" "$app"
  codesign --verify --strict --verbose=2 "$app"

  # Notarize the app itself first so its ticket is stapled to Spar.app and
  # Gatekeeper accepts it offline after it is copied out of the DMG.
  ditto -c -k --keepParent "$app" "$dist/Spar-notarize.zip"
  notarize "$dist/Spar-notarize.zip"
  rm "$dist/Spar-notarize.zip"
  xcrun stapler staple "$app"
else
  # The license files added above break Wails' ad-hoc seal; re-seal so the
  # unsigned app still verifies and launches.
  codesign --force --deep --sign - "$app"
  codesign --verify --deep --strict "$app"
fi

echo "==> Creating $(basename "$dmg")"
stage="$(mktemp -d)"
ditto "$app" "$stage/Spar.app"
ln -s /Applications "$stage/Applications"
hdiutil create -volname "Spar $VERSION" -srcfolder "$stage" -fs HFS+ -format UDZO -ov "$dmg" >/dev/null
rm -rf "$stage"

if [[ "$SIGN" == 1 ]]; then
  codesign --force --timestamp --sign "$SIGN_IDENTITY" "$dmg"
  notarize "$dmg"
  xcrun stapler staple "$dmg"
  echo "==> Gatekeeper checks"
  spctl --assess --type execute --verbose=2 "$app"
  spctl --assess --type open --context context:primary-signature --verbose=2 "$dmg"
fi

(cd "$dist" && shasum -a 256 "$(basename "$dmg")" >SHA256SUMS)
echo "==> Done"
ls -l "$dist"
