#!/usr/bin/env bash
# Runs a go test command and warns for each package whose run passed warn-percent of the timeout.
# usage: check-test-time.sh <timeout-seconds> <warn-percent> <go test command...>
# Exits with the command's status; 2 on bad arguments. A warning never fails: a timing threshold would be flaky.
set -uo pipefail

if [ $# -lt 3 ] || ! [[ $1 =~ ^[0-9]+$ ]] || ! [[ $2 =~ ^[0-9]+$ ]] || [ "$1" -eq 0 ] || [ "$2" -gt 100 ]; then
  echo "usage: check-test-time.sh <timeout-seconds> <warn-percent 0-100> <command...>" >&2
  exit 2
fi
timeout=$1 percent=$2
shift 2

log=$(mktemp)
trap 'rm -f "$log"' EXIT
"$@" 2>&1 | tee "$log"
status=${PIPESTATUS[0]}

# go test prints "ok  <pkg> <secs>s" or "FAIL <pkg> <secs>s" per package.
warnings=$(awk -v limit="$((timeout * percent))" -v timeout="$timeout" -v percent="$percent" '
  ($1 == "ok" || $1 == "FAIL") && $3 ~ /^[0-9.]+s$/ {
    secs = substr($3, 1, length($3) - 1)
    if (secs * 100 > limit) printf "%s took %ss, past %s%% of its %ss timeout; make its tests faster before it turns red\n", $2, secs, percent, timeout
  }' "$log")
if [ -n "$warnings" ]; then
  while IFS= read -r w; do
    echo "::warning title=test time::$w"
    if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then echo "- :warning: $w" >> "$GITHUB_STEP_SUMMARY"; fi
  done <<< "$warnings"
fi
exit "$status"
