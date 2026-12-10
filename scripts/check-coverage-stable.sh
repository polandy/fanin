#!/usr/bin/env bash
# Fails when two Go cover profiles of the same code cover a different count of a package's statements, so a
# package whose coverage moves from run to run is caught before it drifts across the floor; lists each block
# covered in one run only.
# usage: check-coverage-stable.sh <first.out> <second.out> <pkg-dir>   (e.g. internal/sched)
set -uo pipefail

[ $# -eq 3 ] || { echo "usage: $0 <first.out> <second.out> <pkg-dir>" >&2; exit 2; }
first=$1
second=$2
pkg=$3
for f in "$first" "$second"; do
  [ -f "$f" ] || { echo "check-coverage-stable: $f not found; run go test -coverprofile first" >&2; exit 2; }
done

# covered prints each block of pkg with its statement count and whether a run covered it, one line per block.
covered() {
  awk -v pkg="$pkg" '
    NR > 1 {
      split($1, a, ":"); file = a[1]; sub(/\/[^\/]*$/, "", file)
      if (file ~ ("(^|/)" pkg "(/|$)")) {
        stmts[$1] = $2; if ($3 > 0) hit[$1] = 1
      }
    }
    END { for (b in stmts) print b, stmts[b], (b in hit) ? 1 : 0 }' "$1" | sort
}

a=$(covered "$first")
b=$(covered "$second")
[ -n "$a" ] || { echo "check-coverage-stable: $pkg has no statements in $first" >&2; exit 2; }
count() { awk '$3 == 1 { n += $2 } END { print n + 0 }' <<< "$1"; }
na=$(count "$a")
nb=$(count "$b")
if [ "$na" -ne "$nb" ] || [ "$a" != "$b" ]; then
  echo "check-coverage-stable: $pkg covers $na statements in $first but $nb in $second; cover these blocks deterministically:" >&2
  diff <(echo "$a") <(echo "$b") | awk '/^[<>]/ && $4 == 1 { print "  " ($1 == "<" ? "first only: " : "second only: ") $2 }' >&2
  exit 1
fi
echo "check-coverage-stable: $pkg covers the same $na statements in both runs"
