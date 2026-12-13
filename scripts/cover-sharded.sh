#!/usr/bin/env bash
# Profiles one package in shards, each its own `go test -run` under its own timeout, and merges the profiles.
# usage: cover-sharded.sh <out> <pkg-dir> <shards> <timeout-seconds> <warn-percent> [go test flags...]
# Leaves <out>.<shard> beside <out> only when a shard fails.
set -uo pipefail

[ $# -ge 5 ] || { echo "usage: $0 <out> <pkg-dir> <shards> <timeout-seconds> <warn-percent> [go test flags...]" >&2; exit 2; }
out=$1 pkg=$2 shards=$3 timeout=$4 percent=$5
shift 5
parts=()
for ((i = 0; i < shards; i++)); do
  re=$(scripts/test-shards.sh regex "./$pkg/" "$shards" "$i") || exit 2
  echo "coverage shard $((i + 1))/$shards of $pkg"
  scripts/check-test-time.sh "$timeout" "$percent" go test -count=1 "$@" -timeout="${timeout}s" \
    -coverprofile="$out.$i" -run "$re" "./$pkg/" || exit 1
  parts+=("$out.$i")
done
scripts/merge-coverprofiles.sh "$out" "${parts[@]}" || exit 1
rm -f "${parts[@]}"
