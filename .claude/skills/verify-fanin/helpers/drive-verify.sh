#!/usr/bin/env bash
# Verify feature: fanin verify init queues the one-time skill setup task, which then shows in the task list.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
F=verify
id=$(cap "$F" init fanin verify init demo | head -n 1)
cap "$F" task-list fanin task list --project demo > /dev/null
grep -q "$id" "$EVIDENCE_DIR/$F/task-list.out" || { echo "task $id is not in fanin task list" >&2; exit 1; }
echo "verify init: queued $id"
