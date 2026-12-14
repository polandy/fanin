#!/usr/bin/env bash
# The browser tests and the render shots against the render fixture server, in the pinned Playwright container
# (docs/dev/spec/ui.md "Render check"). Usage: scripts/ci-ui.sh [out-dir]; the shots land in out-dir (default render).
# `scripts/ci-ui.sh image` prints the pinned image; `scripts/ci-ui.sh load <tarball>` loads it from the CI cache tarball,
# or pulls it once and saves the tarball when the cache missed.
set -euo pipefail

IMAGE=mcr.microsoft.com/playwright:v1.65.1-noble
case "${1:-}" in
  image) echo "$IMAGE"; exit 0 ;;
  load)
    tarball="${2:?usage: scripts/ci-ui.sh load <tarball>}"
    if [ -s "$tarball" ]; then
      docker load -i "$tarball"
      ! docker image inspect "$IMAGE" > /dev/null 2>&1 || exit 0
    fi
    docker pull "$IMAGE"
    docker save -o "$tarball" "$IMAGE"
    exit 0 ;;
esac
ADDR=127.0.0.1:7421
LARGE_ADDR=127.0.0.1:7422
HUNDREDS_ADDR=127.0.0.1:7423
OUT="${1:-render}"
cd "$(git rev-parse --show-toplevel)"

READY_TIMEOUT_S=50
tmp="$(mktemp -d)"
fixture_pid=""
large_pid=""
hundreds_pid=""
cleanup() {
  status=$?
  [ -z "$fixture_pid" ] || kill "$fixture_pid" 2>/dev/null || true
  [ -z "$large_pid" ] || kill "$large_pid" 2>/dev/null || true
  [ -z "$hundreds_pid" ] || kill "$hundreds_pid" 2>/dev/null || true
  if [ "$status" -ne 0 ]; then
    for f in "$tmp"/*.log; do [ -e "$f" ] && { echo "--- fixture log $f:"; cat "$f"; }; done
  fi
  rm -rf "$tmp"
}
trap cleanup EXIT

go build -tags render -o "$tmp/fixture" ./internal/api/renderfixture/serve
# Ready means the server printed its "listening on" line after it bound the port.
fixture_pid=$(scripts/start-ready.sh "$READY_TIMEOUT_S" "listening on" "$tmp/fixture.log" "$tmp/fixture" -addr "$ADDR")
large_pid=$(scripts/start-ready.sh "$READY_TIMEOUT_S" "listening on" "$tmp/large.log" \
  "$tmp/fixture" -addr "$LARGE_ADDR" -fixture internal/api/testdata/render/large.json)
hundreds_pid=$(scripts/start-ready.sh "$READY_TIMEOUT_S" "listening on" "$tmp/hundreds.log" "$tmp/fixture" -addr "$HUNDREDS_ADDR" -generate)
for a in "$ADDR" "$LARGE_ADDR" "$HUNDREDS_ADDR"; do
  curl -fsS "http://$a/api/v1/health" > /dev/null
done

docker run --rm --network host --user "$(id -u):$(id -g)" -e HOME=/tmp -e "FIXTURE_BASE=http://$ADDR" -v "$PWD:/work" -w /work/scripts/render "$IMAGE" \
  sh -c "npm ci && npm run test:ui && node shoot.js --base=http://$ADDR --large-base=http://$LARGE_ADDR --hundreds-base=http://$HUNDREDS_ADDR --out=../../$OUT"
