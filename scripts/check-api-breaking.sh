#!/usr/bin/env bash
# Fails when the OpenAPI file breaks the API against the same file on the base ref (default: merge base of HEAD and main).
# Usage: check-api-breaking.sh [base-ref] [spec-path]
set -uo pipefail

main_ref=origin/main

script_dir=$(cd "$(dirname "$0")" && pwd)
cd "$(git rev-parse --show-toplevel)" || exit 2
base=${1:-}
spec=${2:-docs/dev/openapi.yaml}

if [[ -z $base ]]; then
  base=$(git merge-base HEAD "$main_ref" 2>/dev/null) ||
    { echo "check-api-breaking: no merge base of HEAD and $main_ref; fetch more history (git fetch --unshallow, or fetch-depth: 0)" >&2; exit 2; }
fi
oasdiff=${OASDIFF:-oasdiff}
command -v "$oasdiff" >/dev/null || { echo "check-api-breaking: $oasdiff not on PATH; run inside nix develop" >&2; exit 2; }
git rev-parse --verify --quiet "$base^{commit}" >/dev/null ||
  { echo "check-api-breaking: base ref $base not found; fetch it (git fetch origin main)" >&2; exit 2; }
[[ -f $spec ]] || { echo "check-api-breaking: $spec is missing; the API contract must exist" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if ! git cat-file -e "$base:$spec" 2>/dev/null; then
  echo "check-api-breaking: $spec is not on $base yet, nothing to compare"
  exit 0
fi
git show "$base:$spec" > "$tmp/base.yaml" || { echo "check-api-breaking: cannot read $spec from $base" >&2; exit 2; }

"$oasdiff" breaking "$tmp/base.yaml" "$spec" --fail-on WARN --severity-levels "$script_dir/oasdiff-severity.txt" \
  --err-ignore "$script_dir/oasdiff-ignore.txt"
case $? in
  0) exit 0 ;;
  1) echo "check-api-breaking: $spec breaks the API against $base; add instead of change, or serve the change under a new version" >&2
     exit 1 ;;
  *) echo "check-api-breaking: oasdiff failed on $spec" >&2; exit 2 ;;
esac
