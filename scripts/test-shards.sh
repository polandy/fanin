#!/usr/bin/env bash
# Splits a package's top-level tests into shards that run as separate `go test -run` invocations.
# usage: test-shards.sh regex <pkg> <shards> <index>   prints the -run regex of shard <index> (0-based)
#        test-shards.sh check <pkg> <shards>           fails unless the shards run every test exactly once
# Exits 2 on bad arguments, a package without tests or a failing go test.
set -uo pipefail

usage() { echo "usage: test-shards.sh regex <pkg> <shards> <index> | check <pkg> <shards>" >&2; exit 2; }

# tests <pkg> [regex]: the sorted top-level test names of the package that match the regex.
tests() {
  local out
  out=$(go test -list "${2:-.*}" "$1") || { echo "test-shards: go test -list failed for $1" >&2; exit 2; }
  grep -E '^(Test|Example|Fuzz)' <<< "$out" | sort
}

shard_regex() { # shard_regex <pkg> <shards> <index>
  local names
  names=$(tests "$1" | awk -v n="$2" -v i="$3" '(NR - 1) % n == i' | paste -sd '|')
  echo "^(${names})\$"
}

[ $# -ge 3 ] || usage
mode=$1 pkg=$2 shards=$3
[[ $shards =~ ^[0-9]+$ ]] && [ "$shards" -gt 0 ] || { echo "test-shards: shards must be a positive number, got '$shards'" >&2; exit 2; }
all=$(tests "$pkg")
[ -n "$all" ] || { echo "test-shards: $pkg has no tests" >&2; exit 2; }

case $mode in
  regex)
    [ $# -eq 4 ] && [[ $4 =~ ^[0-9]+$ ]] && [ "$4" -lt "$shards" ] || usage
    shard_regex "$pkg" "$shards" "$4"
    ;;
  check)
    [ $# -eq 3 ] || usage
    got=$(for ((i = 0; i < shards; i++)); do
      re=$(shard_regex "$pkg" "$shards" "$i")
      [ "$re" = '^()$' ] || tests "$pkg" "$re"
    done | sort)
    if [ "$got" != "$all" ]; then
      echo "test-shards: the $shards shards of $pkg do not run every test exactly once:" >&2
      diff <(echo "$all") <(echo "$got") >&2
      exit 1
    fi
    ;;
  *) usage ;;
esac
