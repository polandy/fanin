#!/usr/bin/env bash
# The browser tests and the render shots against the render fixture server, in the pinned Playwright container
# (docs/dev/spec/ui.md "Render check"). Usage: scripts/ci-ui.sh [out-dir]; the shots land in out-dir (default render).
set -euo pipefail

IMAGE=mcr.microsoft.com/playwright:v1.65.1-noble
ADDR=127.0.0.1:7421
OUT="${1:-render}"
cd "$(git rev-parse --show-toplevel)"

tmp="$(mktemp -d)"
fixture_pid=""
cleanup() {
  [ -z "$fixture_pid" ] || kill "$fixture_pid" 2>/dev/null || true
  rm -rf "$tmp"
}
trap cleanup EXIT

go build -tags render -o "$tmp/fixture" ./internal/api/renderfixture/serve
"$tmp/fixture" -addr "$ADDR" > "$tmp/fixture.log" 2>&1 &
fixture_pid=$!
curl -fsS --retry 50 --retry-connrefused --retry-delay 1 "http://$ADDR/api/v1/health" > /dev/null || { cat "$tmp/fixture.log"; exit 1; }

docker run --rm --network host -e "FIXTURE_BASE=http://$ADDR" -v "$PWD:/work" -w /work/scripts/render "$IMAGE" \
  sh -c "npm ci && npm run test:ui && node shoot.js --base=http://$ADDR --out=../../$OUT"
