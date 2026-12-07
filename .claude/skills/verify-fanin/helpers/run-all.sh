#!/usr/bin/env bash
# One full pass from an empty state dir: Launch, Doctor, Drive, Evidence, Cleanup. Stops the daemon even on failure.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
export EVIDENCE_DIR=${EVIDENCE_DIR:-$(mktemp -d "${TMPDIR:-/tmp}/verify-fanin-evidence.XXXXXX")}
trap '"$HERE/stop.sh"' EXIT
"$HERE/start.sh"
"$HERE/doctor.sh"
"$HERE/drive-cli.sh"
"$HERE/drive-question.sh"
"$HERE/drive-verify.sh"
"$HERE/snapshot-store.sh"
echo "evidence: $EVIDENCE_DIR"
