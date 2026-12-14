#!/usr/bin/env bash
# Usage: deploy-self.sh record | deploy
# The self-deploy step after a merge to fanin's own repo
# (docs/user/install.md#self-deploy-after-a-merge-to-fanins-own-repo).
#   record  fetch the repo and record origin/main as the merged head; quick, safe as a post-merge hook.
#   deploy  record the merged head, drain fanind (`fanin drain`: no new work starts), wait until `fanin deploy ready`
#           names no phase a restart would cut off (a review, gate read, pre-go check, picker, plan, merge, hook,
#           verify run or spawn in flight), run upgrade.sh on exactly that commit and record it as deployed. Any exit after the drain but a finished deploy
#           runs `fanin drain --cancel`, so a failed deploy leaves fanind taking work. Live workers, timers, open questions and gates survive the restart. Prints one line per step.
# Environment: FANIN_REPO (default: the repo holding this script), FANIN_STATE_DIR (the daemon's state directory,
# required), FANIN_REF (default origin/main), FANIN_URL, FANIN_BIN_DIR and FANIN_CONFIG (as upgrade.sh),
# FANIN_DEPLOY_PATHS (paths whose change needs a deploy; default the daemon, the web UI and the build files),
# FANIN_DEPLOY_EVENT_CMD (run as `CMD deployed <commit>` after a deploy, to report it),
# FANIN_IDLE_TIMEOUT and FANIN_IDLE_INTERVAL in seconds (default 2700, the unit's TimeoutStopSec, and 5), FANIN_CLI (default fanin).
set -euo pipefail

die() { echo "deploy-self: $*" >&2; exit 1; }

repo=${FANIN_REPO:-$(cd "$(dirname "$0")/.." && pwd)}
state_dir=${FANIN_STATE_DIR:-}
ref=${FANIN_REF:-origin/main}
cli=${FANIN_CLI:-fanin}
idle_timeout=${FANIN_IDLE_TIMEOUT:-2700}
idle_interval=${FANIN_IDLE_INTERVAL:-5}

[ $# -eq 1 ] || die "give one action: record or deploy"
[ -n "$state_dir" ] || die "the state directory is not set; set FANIN_STATE_DIR to the daemon's state directory"
read -ra deploy_paths <<<"${FANIN_DEPLOY_PATHS:-cmd internal pkg web go.mod go.sum Makefile}"
case $idle_timeout$idle_interval in *[!0-9]*) die "FANIN_IDLE_TIMEOUT and FANIN_IDLE_INTERVAL are whole seconds" ;; esac

# After a drain, any exit but a finished deploy ends the drain again, keeping the exit code.
drained=0
undrain() {
  local status=$?
  trap - EXIT
  if [ "$drained" -eq 1 ]; then
    "$cli" drain --cancel >&2 ||
      echo "deploy-self: fanind is still draining; run \`fanin drain --cancel\` by hand" >&2
  fi
  exit "$status"
}
trap undrain EXIT

skip_status=10 # record_merged's status for a merge that needs no deploy

record_merged() {
  git -C "$repo" fetch --quiet origin || die "cannot fetch origin of $repo; fix the remote"
  head=$(git -C "$repo" rev-parse --verify "$ref^{commit}") || die "cannot resolve $ref in $repo; fix FANIN_REF"
  deployed=$(sed -n 's/.*"deployed" *: *"\([0-9a-f]*\)".*/\1/p' "$state_dir/deploy.json" 2>/dev/null || true)
  if [ -n "$deployed" ] && git -C "$repo" cat-file -e "$deployed^{commit}" 2>/dev/null &&
    git -C "$repo" diff --quiet "$deployed" "$head" -- "${deploy_paths[@]}"; then
    echo "deploy-self: nothing to deploy, $head changes none of ${deploy_paths[*]} since $deployed"
    return "$skip_status"
  fi
  "$cli" deploy merged "$state_dir" "$head" ${FANIN_TASK_ID:+"$FANIN_TASK_ID"}
}

case $1 in
  record) record_merged || [ $? -eq "$skip_status" ] ;;
  deploy)
    record_merged || { [ $? -eq "$skip_status" ] && exit 0; exit 1; }
    # An older fanin lacks drain; deploy ready alone still guards the restart.
    if "$cli" drain; then drained=1; else echo "deploy-self: drain failed; waiting on deploy ready alone" >&2; fi
    waited=0
    echo "deploy-self: waiting until fanind is ready for a restart"
    until why=$("$cli" deploy ready 2>&1); do
      [ "$waited" -lt "$idle_timeout" ] || die "fanind was still not ready after ${idle_timeout}s: $why; run again when it is"
      sleep "$idle_interval"
      waited=$((waited + idle_interval))
      [ "$idle_interval" -gt 0 ] || waited=$((waited + 1))
    done
    echo "deploy-self: deploying $head"
    "$(dirname "$0")/upgrade.sh" "$head"
    drained=0 # upgrade.sh restarted fanind, which ends the drain
    "$cli" deploy deployed "$state_dir" "$head" "$repo"
    echo "deploy-self: deployed $head"
    [ -z "${FANIN_DEPLOY_EVENT_CMD:-}" ] || "$FANIN_DEPLOY_EVENT_CMD" deployed "$head" ||
      echo "deploy-self: reporting the deploy through $FANIN_DEPLOY_EVENT_CMD failed" >&2 ;;
  *) die "unknown action $1; use record or deploy" ;;
esac
