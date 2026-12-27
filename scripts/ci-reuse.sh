#!/usr/bin/env bash
# Whether a push to main may reuse a ci run of the same tree: exit 0 reuse, 1 full run, one line why.
# A source is the merged pull request's head or the commit at fanin/train (docs/dev/guidelines.md, section 5).
# usage: ci-reuse.sh <owner/repo> <commit>   (needs gh and jq; anything unproven is a full run)
set -uo pipefail

full() { echo "ci-reuse: full run: $*"; exit 1; }

[ $# -eq 2 ] || full "usage: $0 <owner/repo> <commit>"
repo=$1
commit=$2
required='["lint","checks","test","coverage","integration","flake","render","full set"]'
train_ref=fanin/train
sha_re='^[0-9a-f]{40}$'
why=

tree_of() { # tree_of <commit>: its tree hash
  local json tree
  json=$(gh api "repos/$repo/git/commits/$1") || return 1
  tree=$(jq -r '.tree.sha' <<<"$json") || return 1
  [[ $tree =~ $sha_re ]] && echo "$tree"
}

proves() { # proves <label> <source commit>: whether it has the pushed tree and passed every ci check; sets why
  local label=$1 src=$2 src_tree runs open
  src_tree=$(tree_of "$src") || { why="cannot read the tree of $label $src"; return 1; }
  [ "$src_tree" = "$tree" ] || { why="the tree of $commit differs from the tree of $label $src"; return 1; }
  runs=$(gh api --paginate "repos/$repo/commits/$src/check-runs?per_page=100&filter=all") ||
    { why="cannot read the check runs of $label $src"; return 1; }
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
    | join(", ")' <<<"$runs") || { why="unexpected check runs of $label $src"; return 1; }
  [ -z "$open" ] || { why="$label $src is not green: $open"; return 1; }
}

pr_head() { # pr_head: sets src to the head of the one merged pull request into main with the pushed merge commit
  local pulls found count
  pulls=$(gh api "repos/$repo/commits/$commit/pulls") || { why="cannot read the pull requests of $commit"; return 1; }
  found=$(jq -r --arg commit "$commit" '
    if type != "array" then error("not a list") else . end
    | map(select(.merged_at != null and .base.ref == "main" and .merge_commit_sha == $commit))
    | "\(length) \(.[0].head.sha)"' <<<"$pulls") || { why="unexpected pull requests of $commit"; return 1; }
  read -r count src <<<"$found"
  [ -n "$count" ] || { why="unexpected pull requests of $commit"; return 1; }
  [ "$count" = 1 ] || { why="$count merged pull requests into main have the merge commit $commit, not one"; return 1; }
  [[ $src =~ $sha_re ]] || { why="unexpected head of the pull request of $commit"; return 1; }
}

train_head() { # train_head: sets src to the commit at fanin/train
  local json
  json=$(gh api "repos/$repo/git/ref/heads/$train_ref") || { why="cannot read $train_ref"; return 1; }
  src=$(jq -r 'if .object.type == "commit" then .object.sha else "" end' <<<"$json") || src=
  [[ $src =~ $sha_re ]] || { why="unexpected ref $train_ref"; return 1; }
}

tree=$(tree_of "$commit") || full "cannot read the tree of $commit"

src=
if pr_head && proves "head" "$src"; then
  echo "ci-reuse: reuse: pull request head $src has the same tree and passed every ci check"
  exit 0
fi
pr_why=$why

src=
if train_head && proves "$train_ref commit" "$src"; then
  echo "ci-reuse: reuse: $train_ref commit $src has the same tree and passed every ci check"
  exit 0
fi
full "pull request: $pr_why; $train_ref: $why"
