#!/usr/bin/env bash
# Read-only check that the run's fanind is the recorded PID, the checkout's build, owns its port and answers.
set -euo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(git -C "$HERE" rev-parse --show-toplevel)
# shellcheck source=lib.sh
. "$HERE/lib.sh"
fail() { echo "doctor: $*" >&2; exit 1; }
pid=$(head -n 1 "$EVIDENCE_DIR/pids.txt")
tr '\0' ' ' < "/proc/$pid/cmdline" | grep -q "$WORK/bin/fanind" || fail "pid $pid is not this run's fanind"
[ -x "$WORK/bin/fanin" ] || fail "no fanin binary in $WORK/bin"
ss -ltnpH "sport = :$PORT" | grep -q "pid=$pid," || fail "port $PORT is not owned by pid $pid"
head=$(git -C "$ROOT" rev-parse --short=12 HEAD)
status=$(fanin status) || fail "fanin status failed against $FANIN_URL"
echo "$status" | head -n 1 | grep -q "($head" || fail "daemon build is not $head: $(echo "$status" | head -n 1)"
echo "$status" | grep -q '^demo ' || fail "project demo is missing from fanin status"
echo "doctor: ok pid=$pid port=$PORT head=$head"
