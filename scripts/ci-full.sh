#!/usr/bin/env bash
# Which CI jobs a run starts, and whether its full set passed (docs/dev/guidelines.md, section 5).
# usage: ci-full.sh plan      env EVENT, REF, FULL_AT_TURN; prints quick=<true|false> and costly=<true|false>
#        ci-full.sh verdict   env NEEDS (toJSON(needs)); exit 0 only when every costly job succeeded or the run is reused
set -uo pipefail

quick_jobs=(lint checks)
costly_jobs=(test coverage integration flake render)

plan() {
  local quick=true costly=true
  case ${EVENT:-}:${REF:-} in
    push:refs/heads/fanin/full) quick=false ;;
    pull_request:*) [ "${FULL_AT_TURN:-}" = true ] && costly=false ;;
  esac
  echo "quick=$quick"
  echo "costly=$costly"
  echo "ci-full: ${EVENT:-?} on ${REF:-?} runs quick jobs ($quick: ${quick_jobs[*]}), costly jobs ($costly: ${costly_jobs[*]})" >&2
}

verdict() {
  local out
  out=$(jq -rs --args '
    if length != 1 or (.[0] | type) != "object" then error("not one object") else .[0] end
    | if .reuse.result == "success" and .reuse.outputs.reuse == "true" then "reused"
      else [ $ARGS.positional[] as $job | (.[$job].result // "missing") as $r | select($r != "success") | "\($job) \($r)" ]
        | if length == 0 then "ok" else "red: " + join(", ") end
      end' "${costly_jobs[@]}" <<<"${NEEDS:-}" 2>/dev/null) || { echo "full set: red: unreadable needs"; exit 1; }
  case $out in
    reused) echo "full set: green: ci-reuse proved this tree passed the full set"; return 0 ;;
    ok) ;;
    *) echo "full set: $out"; exit 1 ;;
  esac
  echo "full set: green: ${costly_jobs[*]} succeeded in this run"
}

case ${1:-} in
  plan) plan ;;
  verdict) verdict ;;
  *) echo "usage: $0 plan|verdict" >&2; exit 2 ;;
esac
