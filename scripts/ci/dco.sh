#!/usr/bin/env bash
# Checks the Developer Certificate of Origin sign-off (https://developercertificate.org)
# on every commit in BASE..HEAD: each needs a "Signed-off-by: Name <email>"
# trailer whose email is the commit author's (git commit -s adds it).
# Merge commits and GitHub bot accounts (Dependabot) are skipped.
#
#   scripts/ci/dco.sh <base> <head>
set -euo pipefail

base="${1:?usage: dco.sh <base> <head>}"
head="${2:?usage: dco.sh <base> <head>}"

failed=0
checked=0
while read -r sha; do
  author="$(git log -1 --format='%ae' "$sha" | tr '[:upper:]' '[:lower:]')"
  subject="$(git log -1 --format='%s' "$sha")"
  if [[ "$author" == *'[bot]@users.noreply.github.com' ]]; then
    echo "skip   ${sha:0:7} $subject (bot)"
    continue
  fi
  checked=$((checked + 1))
  signoffs="$(git log -1 --format='%B' "$sha" | git interpret-trailers --parse |
    sed -n 's/^Signed-off-by: .*<\(.*\)>[[:space:]]*$/\1/p' | tr '[:upper:]' '[:lower:]')"
  if grep -qxF -- "$author" <<<"$signoffs"; then
    echo "ok     ${sha:0:7} $subject"
  else
    echo "::error::${sha:0:7} \"$subject\" has no Signed-off-by for its author <$author>"
    failed=1
  fi
done < <(git rev-list --no-merges --reverse "$base..$head")

if [[ "$failed" == 1 ]]; then
  cat <<'EOF'

Sign off each commit with the author's email (git commit -s). To fix existing commits:
  git rebase --signoff <base>   then   git push --force-with-lease
EOF
  exit 1
fi
echo "DCO: $checked commit(s) signed off"
