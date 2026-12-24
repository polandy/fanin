#!/usr/bin/env bash
# Sourced by the check test scripts: runs one case and counts the failures.
failures=0

expect() { # expect <pass|fail> <name> <command...>
  local want=$1 name=$2
  shift 2
  "$@" >/dev/null 2>&1
  case $? in 0) got=pass ;; 1) got=fail ;; *) got=error ;; esac
  if [ "$got" = "$want" ]; then echo "ok   $name"; else echo "FAIL $name: wanted $want, got $got" >&2; failures=$((failures + 1)); fi
}
