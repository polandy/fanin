#!/usr/bin/env bash
# Fails when a package's statement coverage in a Go cover profile is below the threshold.
# A package directory without Go code (not written yet) is skipped; one with code but no profile entries fails.
# COVERAGE_HEADROOM (points, default 0) is how far below <min-percent> a package may measure before it fails.
# usage: check-coverage.sh <cover.out> <min-percent> <pkg-dir>...   (e.g. internal/gate)
set -uo pipefail

[ $# -ge 3 ] || { echo "usage: $0 <cover.out> <min-percent> <pkg-dir>..." >&2; exit 2; }
profile=$1
min=$2
shift 2
[ -f "$profile" ] || { echo "check-coverage: $profile not found; run go test -coverprofile first" >&2; exit 2; }

headroom=${COVERAGE_HEADROOM:-0}
case $headroom in
  '' | *[!0-9.]* | *.*.*) echo "check-coverage: COVERAGE_HEADROOM=$headroom is not a number of points; set e.g. 1.0" >&2; exit 2 ;;
esac
floor=$(awk -v m="$min" -v h="$headroom" 'BEGIN { print m - h }')

fail=0
for pkg in "$@"; do
  read -r total covered < <(awk -v pkg="$pkg" '
    NR > 1 {
      split($1, a, ":"); file = a[1]; sub(/\/[^\/]*$/, "", file)
      if (file ~ ("(^|/)" pkg "(/|$)")) {
        total += $2; if ($3 > 0) covered += $2
      }
    }
    END { print total + 0, covered + 0 }' "$profile")
  if [ "$total" -eq 0 ]; then
    if [ -n "$(find "$pkg" -name '*.go' -not -name '*_test.go' 2>/dev/null)" ]; then
      echo "check-coverage: $pkg has code but no statements in $profile; add tests" >&2
      fail=1
    else
      echo "check-coverage: $pkg has no code yet, skipped"
    fi
    continue
  fi
  pct=$(awk -v c="$covered" -v t="$total" 'BEGIN { printf "%.1f", 100 * c / t }')
  if awk -v p="$pct" -v m="$floor" 'BEGIN { exit !(p < m) }'; then
    echo "check-coverage: $pkg covers $pct% of statements, below $min% minus $headroom points headroom" >&2
    fail=1
  else
    echo "check-coverage: $pkg $pct% (min $min%, floor $floor%)"
  fi
done
exit "$fail"
