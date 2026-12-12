#!/usr/bin/env bash
# CLI and pipeline view: capture version, status, task list and the pipeline page.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
F=cli
cap "$F" version fanin version
cap "$F" status fanin status
grep -q '^demo ' "$EVIDENCE_DIR/$F/status.out"
cap "$F" task-list fanin task list --project demo
"$HERE/shot.sh" web-ui pipeline pipeline 'demo'
