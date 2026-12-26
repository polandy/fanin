#!/usr/bin/env bash
# Queue a task in the run's fanind: queue-task.sh <feature> <name> <analyze|task|plan> <text>; prints the task ID.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
feature=$1 name=$2 kind=$3 text=$4
if [ "${FANIN_QUEUE_VIA:-cli}" = api ]; then
  # Only where the executing environment forbids `fanin task add`: the same route the CLI posts to.
  body=$(jq -n --arg k "$kind" --arg t "$text" '{project: "demo", accept_warnings: true} + {($k): $t}')
  mkdir -p "$EVIDENCE_DIR/$feature"
  printf 'POST /api/v1/tasks %s\n' "$body" > "$EVIDENCE_DIR/$feature/$name.cmd"
  "$HERE/api.py" --token "$FANIN_TOKEN" --body "$body" POST /api/v1/tasks > "$EVIDENCE_DIR/$feature/$name.out"
  echo 0 > "$EVIDENCE_DIR/$feature/$name.exit"
  jq -r .id "$EVIDENCE_DIR/$feature/$name.out"
else
  cap "$feature" "$name" fanin task add --accept-warnings --project demo "--$kind" "$text" | head -n 1
fi
