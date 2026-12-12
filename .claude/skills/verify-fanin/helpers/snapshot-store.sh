#!/usr/bin/env bash
# Resulting store state as evidence: the daemon's own tasks and events, read through its API.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
mkdir -p "$EVIDENCE_DIR/store"
for path in tasks events; do
  "$HERE/api.py" --token "$FANIN_TOKEN" GET "/api/v1/$path" > "$EVIDENCE_DIR/store/$path.json"
done
echo "store snapshot: $EVIDENCE_DIR/store"
