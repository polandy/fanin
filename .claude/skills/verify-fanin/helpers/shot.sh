#!/usr/bin/env bash
# Screenshot a web UI route in the pinned Playwright container: shot.sh <feature> <name> <route> <expected-text-regexp>.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
feature=$1 name=$2 route=$3 expected=$4
IMAGE=mcr.microsoft.com/playwright:v1.65.1-noble # the version scripts/render/package.json pins
PW="$WORK/pw"
docker_run() {
  local cidfile
  cidfile=$(mktemp -u "$WORK/cid.XXXXXX")
  # --cidfile records the container ID so Cleanup can stop it; --network host reaches the daemon on loopback.
  docker run --rm --network host --user "$(id -u):$(id -g)" -e HOME=/tmp --cidfile "$cidfile" \
    -v "$PW:/pw" -v "$EVIDENCE_DIR:/evidence" -w /pw "$IMAGE" "$@" &
  local job=$!
  until [ -s "$cidfile" ] || ! kill -0 "$job" 2> /dev/null; do :; done
  [ -s "$cidfile" ] && cat "$cidfile" >> "$EVIDENCE_DIR/containers.txt" && echo >> "$EVIDENCE_DIR/containers.txt"
  wait "$job"
}
if [ ! -d "$PW/node_modules/playwright" ]; then
  mkdir -p "$PW"
  ROOT=$(git -C "$HERE" rev-parse --show-toplevel)
  cp "$HERE/ui.mjs" "$PW/ui.mjs"
  # The repo's own render package pins playwright; its lockfile makes the install reproducible.
  cp "$ROOT/scripts/render/package.json" "$ROOT/scripts/render/package-lock.json" "$PW/"
  docker_run npm ci --omit=dev --no-audit --no-fund > "$EVIDENCE_DIR/npm-ci.log" 2>&1
fi
mkdir -p "$EVIDENCE_DIR/$feature"
docker_run node ui.mjs "$FANIN_URL" "$route" "/evidence/$feature/$name" "$expected"
echo "shot: $EVIDENCE_DIR/$feature/$name.png"
