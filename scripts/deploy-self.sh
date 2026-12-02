#!/usr/bin/env bash
# Usage: deploy-self.sh record | deploy
# The self-deploy step after a merge to fanin's own repo (docs/user/install.md#self-deploy-after-a-merge-to-fanins-own-repo).
#   record  fetch the repo and record origin/main as the merged head; quick, safe as a post-merge hook.
#   deploy  record the merged head, wait until no merge is in flight, run upgrade.sh on exactly that commit and
#           record it as deployed. Prints one line per step.
# Environment: FANIN_REPO (default: the repo holding this script), FANIN_STATE_DIR (the daemon's state directory,
# required), FANIN_REF (default origin/main), FANIN_URL, FANIN_BIN_DIR and FANIN_CONFIG (as upgrade.sh),
# FANIN_IDLE_TIMEOUT and FANIN_IDLE_INTERVAL in seconds (default 1800 and 5), FANIN_CLI (default fanin).
set -euo pipefail

die() { echo "deploy-self: $*" >&2; exit 1; }

repo=${FANIN_REPO:-$(cd "$(dirname "$0")/.." && pwd)}
state_dir=${FANIN_STATE_DIR:-}
ref=${FANIN_REF:-origin/main}
cli=${FANIN_CLI:-fanin}
idle_timeout=${FANIN_IDLE_TIMEOUT:-1800}
idle_interval=${FANIN_IDLE_INTERVAL:-5}

[ $# -eq 1 ] || die "give one action: record or deploy"
[ -n "$state_dir" ] || die "the state directory is not set; set FANIN_STATE_DIR to the daemon's state directory"
case $idle_timeout$idle_interval in *[!0-9]*) die "FANIN_IDLE_TIMEOUT and FANIN_IDLE_INTERVAL are whole seconds" ;; esac

record_merged() {
  git -C "$repo" fetch --quiet origin || die "cannot fetch origin of $repo; fix the remote"
  head=$(git -C "$repo" rev-parse --verify "$ref^{commit}") || die "cannot resolve $ref in $repo; fix FANIN_REF"
  "$cli" deploy merged "$state_dir" "$head"
}

case $1 in
  record) record_merged ;;
  deploy)
    record_merged
    waited=0
    echo "deploy-self: waiting for no merge in flight"
    until "$cli" deploy idle >/dev/null 2>&1; do
      [ "$waited" -lt "$idle_timeout" ] || die "a merge was still in flight after ${idle_timeout}s; run again when it has landed"
      sleep "$idle_interval"
      waited=$((waited + idle_interval))
      [ "$idle_interval" -gt 0 ] || waited=$((waited + 1))
    done
    echo "deploy-self: deploying $head"
    "$(dirname "$0")/upgrade.sh" "$head"
    "$cli" deploy deployed "$state_dir" "$head"
    echo "deploy-self: deployed $head" ;;
  *) die "unknown action $1; use record or deploy" ;;
esac
