#!/usr/bin/env bash
# Fails when a go statement appears in non-test Go code outside internal/safego.
# usage: check-go-statements.sh [dir...]   (default: cmd internal pkg)
set -uo pipefail

dirs=("$@")
[ ${#dirs[@]} -eq 0 ] && dirs=(cmd internal pkg)
existing=()
for d in "${dirs[@]}"; do [ -d "$d" ] && existing+=("$d"); done
[ ${#existing[@]} -eq 0 ] && exit 0

found=$(grep -rnE '^[[:space:]]*go[[:space:]]+[A-Za-z_(]' --include='*.go' --exclude='*_test.go' "${existing[@]}")
[ $? -gt 1 ] && { echo "check-go-statements: grep failed" >&2; exit 2; }
hits=$(grep -vE '(^|/)internal/safego/' <<< "$found")
if [ -n "$hits" ]; then
  echo "check-go-statements: go statements are only allowed in internal/safego; start goroutines with safego.Go:" >&2
  echo "$hits" >&2
  exit 1
fi
