#!/usr/bin/env bash
# Usage: check.sh <markers|dropped|all> [dir [merge-rev]]; the merge commit to inspect defaults to HEAD.
# markers: tracked files outside vendor/ with conflict markers; dropped: files the first parent of HEAD (a merge)
# added since the merge base and HEAD lacks, unless the merge message names them. Exit 1 on a finding, 2 on error.
set -uo pipefail

mode=${1:-all}
rev=${3:-HEAD}
cd "${2:-.}" || exit 2
git rev-parse --git-dir >/dev/null 2>&1 || { echo "check-merge: $(pwd) is not a git work tree" >&2; exit 2; }
status=0

markers() {
  local hits files
  hits=$(git grep -nIE '^(<<<<<<<|>>>>>>>)( |$)' -- . ':!vendor'); rc=$?
  [ "$rc" -le 1 ] || { echo "check-merge: git grep failed" >&2; exit 2; }
  # A line of "=======" alone counts only in a file that also has an opening marker.
  files=$(git grep -lIE '^<<<<<<<( |$)' -- . ':!vendor')
  for f in $files; do
    hits+=$'\n'$(git grep -nIE '^=======$' -- "$f")
  done
  hits=$(printf '%s\n' "$hits" | sed '/^$/d' | sort -t: -k1,1 -k2,2n)
  if [ -n "$hits" ]; then
    echo "check-merge: conflict markers committed (resolve them and remove the marker lines):" >&2
    echo "$hits" >&2
    status=1
  fi
}

dropped() {
  git rev-parse -q --verify "$rev^2" >/dev/null || return 0
  local base added gone msg f
  base=$(git merge-base "$rev^1" "$rev^2") || { echo "check-merge: no merge base for HEAD" >&2; exit 2; }
  added=$(git diff --diff-filter=A --name-only "$base" "$rev^1") || exit 2
  gone=$(git diff --diff-filter=D --name-only "$rev^1" "$rev") || exit 2
  msg=$(git log -1 --format=%B "$rev")
  while IFS= read -r f; do
    [ -n "$f" ] || continue
    printf '%s\n' "$added" | grep -qxF -- "$f" || continue
    case $msg in *"$f"*) continue ;; esac
    echo "check-merge: the merge $(git rev-parse --short "$rev") drops $f, which the branch added since the merge base; restore it (git checkout $rev^1 -- $f) or name it in the merge message" >&2
    status=1
  done <<<"$gone"
}

case $mode in
  markers) markers ;;
  dropped) dropped ;;
  all) markers; dropped ;;
  *) echo "usage: check.sh <markers|dropped|all> [dir]" >&2; exit 2 ;;
esac
exit $status
