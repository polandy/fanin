#!/usr/bin/env bash
# Stop only what the run started (exact PIDs and container IDs), remove its work dir, keep the evidence.
set -uo pipefail
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to the evidence directory of the run}"
pids=()
if [ -s "$EVIDENCE_DIR/pids.txt" ]; then
  while read -r pid; do
    [ -n "$pid" ] || continue
    pids+=("$pid")
    kill -TERM -- "-$pid" 2> /dev/null || kill -TERM "$pid" 2> /dev/null
  done < "$EVIDENCE_DIR/pids.txt"
fi
if [ -s "$EVIDENCE_DIR/containers.txt" ]; then
  while read -r cid; do
    [ -n "$cid" ] && docker stop "$cid" > /dev/null 2>&1
  done < "$EVIDENCE_DIR/containers.txt"
fi
# Block on the exit of each recorded PID, bounded.
for pid in "${pids[@]}"; do
  timeout 20 tail --pid="$pid" -f /dev/null 2> /dev/null
done
[ -f "$EVIDENCE_DIR/work-dir.txt" ] && rm -rf -- "$(cat "$EVIDENCE_DIR/work-dir.txt")"
echo "stop: evidence kept in $EVIDENCE_DIR"
