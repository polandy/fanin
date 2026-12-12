#!/usr/bin/env bash
# Owner question end to end: a worker (fake herdr boundary) asks, the owner sees it in the CLI and the web UI, answers it.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
F=owner-questions
WAIT_S=60
mkdir -p "$EVIDENCE_DIR/$F"

task=$("$HERE/queue-task.sh" "$F" task-add task "Verify the owner question path")
echo "$task" > "$EVIDENCE_DIR/$F/task-id.txt"

# The scheduler starts a run through the fake herdr; its mcp.json carries the run's id and token.
seq=0
until mcp=$(ls "$WORK"/data/runs/*/mcp.json 2> /dev/null | head -n 1) && [ -n "$mcp" ]; do
  line=$(timeout "$WAIT_S" fanin wait --after "$seq") || { echo "no run started within ${WAIT_S}s" >&2; exit 1; }
  seq=$(echo "$line" | grep -o '^[0-9]*' || echo "$seq")
done
run=$(jq -r '.mcpServers[].env.FANIN_RUN_ID' "$mcp")
token=$(jq -r '.mcpServers[].env.FANIN_RUN_TOKEN' "$mcp")

# Worker side: a non-routine class, since fanin refuses routine questions; the ask blocks until the owner answers, so it runs in the background.
body='{"question":"Ship the verify fixture as is?","options":[{"label":"Ship it","description":"keep the fixture"},{"label":"Rework","description":"change it first"}],"recommended":1,"class":"deploy"}'
"$HERE/api.py" --token "$token" --body "$body" POST "/api/v1/runs/$run/ask" > "$EVIDENCE_DIR/$F/ask-answer.json" &
ask=$!

# Owner side: the question is an owner event, then shows in the CLI and the web UI.
timeout "$WAIT_S" fanin wait --owner --after 0 > "$EVIDENCE_DIR/$F/wait-owner.out"
cat "$EVIDENCE_DIR/$F/wait-owner.out"
cap "$F" overview fanin overview > /dev/null
grep -q 'needs_owner' "$EVIDENCE_DIR/$F/overview.out" || { echo "no needs_owner task in fanin overview" >&2; exit 1; }
"$HERE/shot.sh" "$F" needs-owner needs 'Ship the verify fixture'
cap "$F" answer fanin answer "$task" 1
wait "$ask"
jq -e '.owner == true and .option == 1' "$EVIDENCE_DIR/$F/ask-answer.json" > /dev/null
echo "owner question: answered, worker saw $(jq -r .answer "$EVIDENCE_DIR/$F/ask-answer.json")"
