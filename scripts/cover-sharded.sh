#!/usr/bin/env bash
# Profiles one package in shards, each its own `go test -run` under its own timeout, and merges the profiles.
# usage: cover-sharded.sh <timeout-seconds> <warn-percent> <shards> <out> <pkg-dir> [go test flags...]
set -uo pipefail

[ $# -ge 5 ] || { echo "usage: $0 <timeout-seconds> <warn-percent> <shards> <out> <pkg-dir> [go test flags...]" >&2; exit 2; }
timeout=$1 warn=$2 shards=$3 out=$4 pkg=$5
shift 5
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
parts=()
for ((i = 0; i < shards; i++)); do
  regex=$(scripts/test-shards.sh regex "./$pkg" "$shards" "$i") || exit 2
  echo "coverage shard $((i + 1))/$shards of $pkg"
  scripts/check-test-time.sh "$timeout" "$warn" go test -count=1 -timeout="${timeout}s" "$@" \
    -coverprofile="$dir/$i.out" -run "$regex" "./$pkg/" || exit 1
  parts+=("$dir/$i.out")
done
scripts/merge-coverage.sh "$out" "${parts[@]}"
