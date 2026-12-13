#!/usr/bin/env bash
# Merges Go cover profiles of one mode into one: a block counts as covered when any input covered it.
# usage: merge-coverage.sh <out> <profile>...   (exit 2 on bad arguments or mixed modes)
set -uo pipefail

[ $# -ge 2 ] || { echo "usage: $0 <out> <profile>..." >&2; exit 2; }
out=$1
shift
for f in "$@"; do
  [ -f "$f" ] || { echo "merge-coverage: $f not found; run go test -coverprofile first" >&2; exit 2; }
done
mode=$(head -n 1 "$1")
for f in "$@"; do
  [ "$(head -n 1 "$f")" = "$mode" ] || { echo "merge-coverage: $f has another mode than $1; profile all with one -covermode" >&2; exit 2; }
done
tmp=$(mktemp)
{
  echo "$mode"
  awk 'FNR > 1 { n[$1 " " $2] += $3 } END { for (b in n) print b, n[b] }' "$@" | sort
} > "$tmp" && mv "$tmp" "$out"
