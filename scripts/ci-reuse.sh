#!/usr/bin/env bash
# Whether a push to main may reuse the ci run of its pull request head: exit 0 reuse, 1 full run, one line why.
# usage: ci-reuse.sh <owner/repo> <commit>   (needs gh and jq; anything unproven is a full run)
set -uo pipefail

full() { echo "ci-reuse: full run: $*"; exit 1; }

[ $# -eq 2 ] || full "usage: $0 <owner/repo> <commit>"
repo=$1
commit=$2
required='["lint","checks","test","coverage","integration","flake","render"]'
sha_re='^[0-9a-f]{40}$'

pulls=$(gh api "repos/$repo/commits/$commit/pulls") || full "cannot read the pull requests of $commit"
found=$(jq -r --arg commit "$commit" '
  if type != "array" then error("not a list") else . end
  | map(select(.merged_at != null and .base.ref == "main" and .merge_commit_sha == $commit))
  | "\(length) \(.[0].head.sha)"' <<<"$pulls") || full "unexpected pull requests of $commit"
read -r count head <<<"$found"
[ -n "$count" ] || full "unexpected pull requests of $commit"
[ "$count" = 1 ] || full "$count merged pull requests into main have the merge commit $commit, not one"
[[ $head =~ $sha_re ]] || full "unexpected head of the pull request of $commit"

tree_of() { # tree_of <commit>: its tree hash
  local json tree
  json=$(gh api "repos/$repo/git/commits/$1") || return 1
  tree=$(jq -r '.tree.sha' <<<"$json") || return 1
  [[ $tree =~ $sha_re ]] && echo "$tree"
}
tree=$(tree_of "$commit") || full "cannot read the tree of $commit"
head_tree=$(tree_of "$head") || full "cannot read the tree of head $head"
[ "$tree" = "$head_tree" ] || full "the tree of $commit differs from the tree of head $head"

runs=$(gh api --paginate "repos/$repo/commits/$head/check-runs?per_page=100&filter=all") ||
  full "cannot read the check runs of head $head"
# The newest run of a name has the highest id.
open=$(jq -rs --argjson required "$required" '
  if length == 0 or any(.[]; (.check_runs | type) != "array") then error("no check run list") else . end
  | [.[].check_runs[] | select(.app.slug == "github-actions")] as $runs
  | [ $required[] as $name
      | ($runs | map(select(.name == $name)) | max_by(.id)) as $run
      | if $run == null then "\($name) missing"
        elif $run.status != "completed" then "\($name) \($run.status)"
        elif $run.conclusion != "success" then "\($name) \($run.conclusion)"
        else empty end ]
  | join(", ")' <<<"$runs") || full "unexpected check runs of head $head"
[ -z "$open" ] || full "head $head is not green: $open"

echo "ci-reuse: reuse: pull request head $head has the same tree and passed every ci check"
