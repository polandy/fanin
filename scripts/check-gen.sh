#!/usr/bin/env bash
# gen-check: internal/api/gen equals what oapi-codegen makes of the spec (default docs/dev/openapi.yaml).
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
spec=${1:-docs/dev/openapi.yaml}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
go tool oapi-codegen -config internal/api/gen/oapi-codegen.yaml -o "$tmp/client.gen.go" "$spec"
if ! diff -u internal/api/gen/client.gen.go "$tmp/client.gen.go"; then
  echo "internal/api/gen is stale: run make gen and commit the result"
  exit 1
fi
