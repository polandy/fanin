#!/usr/bin/env bash
# Merges Go cover profiles of the same mode into one: a block's count is the sum of its counts.
# usage: merge-coverprofiles.sh <out> <profile>...   (all profiles share one "mode:" line)
set -uo pipefail

[ $# -ge 2 ] || { echo "usage: $0 <out> <profile>..." >&2; exit 2; }
out=$1
shift
for f in "$@"; do
  [ -f "$f" ] || { echo "merge-coverprofiles: $f not found; run go test -coverprofile first" >&2; exit 2; }
done
mode=$(head -n 1 "$1")
for f in "$@"; do
  [ "$(head -n 1 "$f")" = "$mode" ] || { echo "merge-coverprofiles: $f has '$(head -n 1 "$f")', want '$mode'; run every profile in one mode" >&2; exit 2; }
done
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
{
  echo "$mode"
  awk 'FNR > 1 { stmts[$1] = $2; count[$1] += $3 } END { for (b in stmts) print b, stmts[b], count[b] }' "$@" | sort
} > "$tmp" && mv "$tmp" "$out"
