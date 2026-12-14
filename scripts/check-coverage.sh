#!/usr/bin/env bash
# Fails when a package's statement coverage in a Go cover profile is below its floor in the floors file.
# A package directory without Go code (not written yet) is skipped; one with code but no profile entries fails.
# A package more than HINT_MARGIN points above its floor prints a hint to raise it; floors only rise.
# usage: check-coverage.sh <cover.out> <floors-file>   (lines: <pkg-dir> <percent>, e.g. "internal/gate 98.1")
set -uo pipefail

HINT_MARGIN=1.0

[ $# -eq 2 ] || { echo "usage: $0 <cover.out> <floors-file>" >&2; exit 2; }
profile=$1
floors=$2
[ -f "$profile" ] || { echo "check-coverage: $profile not found; run go test -coverprofile first" >&2; exit 2; }
[ -f "$floors" ] || { echo "check-coverage: $floors not found; list one '<pkg-dir> <percent>' line per package" >&2; exit 2; }

fail=0
while read -r pkg floor extra; do
  case $pkg in '' | '#'*) continue ;; esac
  case $floor in
    '' | *[!0-9.]* | *.*.*) echo "check-coverage: $floors: '$pkg $floor' needs a percent such as 90.5" >&2; exit 2 ;;
  esac
  [ -z "$extra" ] || { echo "check-coverage: $floors: '$pkg $floor $extra' has extra fields; use '<pkg-dir> <percent>'" >&2; exit 2; }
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
  # Tenths of a percent, truncated, so a floor taken from this output never rounds above the measurement.
  verdict=$(awk -v c="$covered" -v t="$total" -v f="$floor" -v h="$HINT_MARGIN" 'BEGIN {
    p = int(1000 * c / t); fl = int(f * 10 + 0.5); hm = int(h * 10 + 0.5)
    printf "%.1f ", p / 10
    print (p < fl) ? "below" : (p - fl > hm) ? "raise" : "ok"
  }')
  pct=${verdict% *}
  case ${verdict#* } in
    below)
      echo "check-coverage: $pkg covers $pct% of statements, below its floor $floor% in $floors; add tests" >&2
      fail=1 ;;
    raise)
      echo "check-coverage: $pkg $pct% (floor $floor%); raise the floor in $floors to $pct" ;;
    *)
      echo "check-coverage: $pkg $pct% (floor $floor%)" ;;
  esac
done < "$floors"
exit "$fail"
