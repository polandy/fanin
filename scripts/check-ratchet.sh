#!/usr/bin/env bash
# Fails when a quality number is worse than the baseline, or better and the baseline is not lowered.
# usage: check-ratchet.sh <baseline.json> [current.json]   (default current: ratchet-measure.sh output)
set -uo pipefail

[ $# -ge 1 ] || { echo "usage: $0 <baseline.json> [current.json]" >&2; exit 2; }
baseline=$1
[ -f "$baseline" ] || { echo "check-ratchet: $baseline not found" >&2; exit 2; }
if [ $# -ge 2 ]; then
  current=$(cat "$2") || exit 2
else
  current=$("$(dirname "$0")/ratchet-measure.sh") || exit 2
fi

# One "name base cur" line per number; lint rules are flattened as lint.<rule>.
flat='def flat: (del(.lint)), (.lint // {} | with_entries(.key |= "lint." + .)); flat'
table=$(jq -rn --slurpfile b "$baseline" --argjson c "$current" "
  def f: $flat;
  (\$b[0] | [f] | add) as \$bb | (\$c | [f] | add) as \$cc
  | ((\$bb | keys) + (\$cc | keys) | unique)[] | [., (\$bb[.] // 0), (\$cc[.] // 0)] | @tsv") || { echo "check-ratchet: unreadable baseline or current numbers" >&2; exit 2; }

fail=0
while IFS=$'\t' read -r name base cur; do
  [ -n "$name" ] || continue
  if [ "$cur" -gt "$base" ]; then
    echo "check-ratchet: $name is $cur, baseline $base: it got worse; fix it" >&2
    fail=1
  elif [ "$cur" -lt "$base" ]; then
    echo "check-ratchet: $name is $cur, baseline $base: it got better; lower $baseline to $cur in this PR" >&2
    fail=1
  fi
done <<<"$table"
exit "$fail"
