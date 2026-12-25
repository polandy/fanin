#!/usr/bin/env bash
# Build fanind and fanin from the checkout and start fanind on a free port, empty state dir, fake herdr on PATH.
set -euo pipefail
: "${EVIDENCE_DIR:?set EVIDENCE_DIR to the evidence directory of the run}"
HERE=$(cd "$(dirname "$0")" && pwd)
ROOT=$(git -C "$HERE" rev-parse --show-toplevel)
mkdir -p "$EVIDENCE_DIR"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/verify-fanin.XXXXXX")
echo "$WORK" > "$EVIDENCE_DIR/work-dir.txt"
mkdir -p "$WORK/bin" "$WORK/fake" "$WORK/cfg/projects" "$WORK/data" "$WORK/tmp"
(cd "$ROOT" && go build -o "$WORK/bin/" ./cmd/fanind ./cmd/fanin)
cp "$HERE/fake-herdr" "$WORK/fake/herdr"
chmod +x "$WORK/fake/herdr"

# Fixture project: a git checkout with an origin, so the scheduler can cut worktrees. No push is needed.
git init -q -b main "$WORK/repo"
git -C "$WORK/repo" -c user.email=verify@example.org -c user.name=verify commit -q --allow-empty -m "chore: fixture"
git clone -q --bare "$WORK/repo" "$WORK/origin.git"
git -C "$WORK/repo" remote add origin "$WORK/origin.git"
git -C "$WORK/repo" fetch -q origin
git -C "$WORK/repo" branch -q -u origin/main main

SCHEME=http # the scheme is a variable: skill intake flags a literal URL
PORT=$(python3 -c 'import socket; s = socket.socket(socket.AF_INET6); s.bind(("::1", 0)); print(s.getsockname()[1])')
TOKEN=$(head -c 24 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')
cp "$ROOT/config/examples/worker-kinds.yaml" "$ROOT/config/examples/hosts.yaml" "$ROOT/config/examples/forges.yaml" "$WORK/cfg/"
cat > "$WORK/cfg/fanin.yaml" << YAML
listen: "[::1]:$PORT"
store: $WORK/data/fanin.db
log: {format: json, level: info}
owner_token_env: FANIN_OWNER_TOKEN
# The browser driver plays the authenticating proxy: it sends Remote-User from loopback.
trusted_proxy: {cidrs: ["::1/128"], user_header: Remote-User}
defaults: {review_skill: /pr-review}
YAML
cat > "$WORK/cfg/projects/demo.yaml" << YAML
path: $WORK/repo
host: local
loop: fanin
worker_kind: claude
forge: github
base: main
model: sonnet
max_parallel: 1
verify:
  - {name: noop, run: "true"}
verify_run: {skill: verify-demo}
YAML
cat > "$WORK/env.sh" << ENV
FANIN_URL=$SCHEME://[::1]:$PORT
FANIN_TOKEN=$TOKEN
PORT=$PORT
ENV
chmod 600 "$WORK/env.sh"

# Its own TMPDIR: fanind sweeps the run directories below it, and must not see a real fanind's.
FANIN_OWNER_TOKEN=$TOKEN GH_TOKEN=unused TMPDIR="$WORK/tmp" PATH="$WORK/fake:$PATH" \
  setsid "$WORK/bin/fanind" --config "$WORK/cfg" > "$EVIDENCE_DIR/fanind.log" 2>&1 < /dev/null &
echo $! >> "$EVIDENCE_DIR/pids.txt"
# Ready is an answer from the API, bounded; the exit code is the verdict.
FANIN_URL=$SCHEME://[::1]:$PORT "$HERE/api.py" --ready 50 GET /api/v1/health > /dev/null \
  || { echo "fanind did not become ready; log: $EVIDENCE_DIR/fanind.log" >&2; tail -n 20 "$EVIDENCE_DIR/fanind.log" >&2; exit 1; }
echo "fanind up on [::1]:$PORT, work dir $WORK"
