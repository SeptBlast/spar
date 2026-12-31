#!/usr/bin/env bash
# Tells CI whether a pull request changes anything besides documentation.
# Prints "code=true" or "code=false" (append it to $GITHUB_OUTPUT).
#
# Documentation is: anything under docs/, any *.md file, LICENSE and NOTICE.
# Every other path, including deletes and renames out of docs/, is code.
# An empty diff counts as code, so nothing is skipped by accident.
#
#   scripts/ci/code-changed.sh <base> <head>
set -euo pipefail

base="${1:?usage: code-changed.sh <base> <head>}"
head="${2:?usage: code-changed.sh <base> <head>}"

# Both sides of renames and copies, so moving a file into docs/ is still code.
files="$(git diff --name-only --no-renames "$base...$head")"
if [[ -z "$files" ]]; then
  echo "no changed files" >&2
  echo "code=true"
  exit 0
fi

code=false
while IFS= read -r f; do
  case "$f" in
    docs/* | *.md | LICENSE | NOTICE) echo "docs   $f" >&2 ;;
    *)
      echo "code   $f" >&2
      code=true
      ;;
  esac
done <<<"$files"
echo "code=$code"
