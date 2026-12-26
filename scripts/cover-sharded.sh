#!/usr/bin/env bash
# Profiles one package in shards, each its own `go test -run` under its own timeout, and merges the profiles.
# At most <jobs> shards run at once (scripts/run-parallel.sh); the profiles merge in shard order.
# usage: cover-sharded.sh <timeout-seconds> <warn-percent> <shards> <jobs> <out> <pkg-dir> [go test flags...]
set -uo pipefail

[ $# -ge 6 ] || { echo "usage: $0 <timeout-seconds> <warn-percent> <shards> <jobs> <out> <pkg-dir> [go test flags...]" >&2; exit 2; }
timeout=$1 warn=$2 shards=$3 jobs=$4 out=$5 pkg=$6
shift 6
dir=$(mktemp -d)
runner=""
stop() { # stop <exit status>
  [ -z "$runner" ] || { kill -TERM "$runner"; wait "$runner"; } 2>/dev/null
  exit "$1"
}
trap 'rm -rf "$dir"' EXIT
trap 'stop 130' INT
trap 'stop 143' TERM
trap 'stop 129' HUP

run() { # run <jobs> <lines>: in the background, so that a signal reaches the trap at once
  scripts/run-parallel.sh "$1" <<< "$2" &
  runner=$!
  wait "$runner"
}

test_cmd=(go test -count=1 "-timeout=${timeout}s" "$@")
lines="" parts=()
for ((i = 0; i < shards; i++)); do
  regex=$(scripts/test-shards.sh regex "./$pkg" "$shards" "$i") || exit 2
  printf -v cmd '%q ' scripts/check-test-time.sh "$timeout" "$warn" "${test_cmd[@]}" "-coverprofile=$dir/$i.out" -run "$regex" "./$pkg/"
  lines+="coverage shard $((i + 1))/$shards of $pkg"$'\t'"$cmd"$'\n'
  parts+=("$dir/$i.out")
done
# One compile up front, so the shards do not all build the same package.
printf -v cmd '%q ' "${test_cmd[@]}" -cover -run '^$' "./$pkg/"
run 1 "compile the coverage tests of $pkg"$'\t'"$cmd" || exit 1
run "$jobs" "${lines%$'\n'}" || exit 1
scripts/merge-coverage.sh "$out" "${parts[@]}"
