#!/usr/bin/env bash
# Starts a server in the background and waits until its log shows the readiness line; prints the server's pid.
# Fails with the server's exit status and log when it exits first, or with its log when the deadline passes.
# usage: start-ready.sh <timeout-s> <ready-text> <log> <command...>
set -uo pipefail

POLL_S=0.1

if [ $# -lt 4 ]; then
  echo "usage: start-ready.sh <timeout-s> <ready-text> <log> <command...>" >&2
  exit 2
fi
timeout_s=$1 ready=$2 log=$3
shift 3

fail() { # fail <message>: print the message and the server's log, exit 1
  echo "start-ready: $*; its log ($log):" >&2
  cat "$log" >&2
  exit 1
}

"$@" > "$log" 2>&1 &
pid=$!
deadline=$((SECONDS + timeout_s))
until grep -qF -- "$ready" "$log"; do
  if ! kill -0 "$pid" 2>/dev/null; then
    wait "$pid"
    fail "$1 exited with status $? before it printed '$ready'"
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    kill "$pid" 2>/dev/null
    fail "$1 printed no '$ready' within ${timeout_s}s"
  fi
  sleep "$POLL_S"
done
echo "$pid"
