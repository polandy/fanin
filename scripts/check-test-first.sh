#!/usr/bin/env bash
# Test first: on origin/main..HEAD the first commit touching production Go code
# (cmd/, internal/, pkg/) must come after a commit touching a _test.go file.
# A package only tests import counts as test code.
# Exempt: release branches, chore(deps) commits, and a `Test-First: none (pure move)` or
# `Test-First: none (config only)` trailer, whose reason fanind's review proves (docs/dev/spec/review.md).
set -uo pipefail

# git grep pathspecs are relative to the current directory.
cd "$(git rev-parse --show-toplevel)" || exit 2

base=${TEST_FIRST_BASE:-origin/main}
branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null)
[ "$branch" = HEAD ] && branch=${GITHUB_HEAD_REF:-HEAD}
case $branch in release-please--* | release/*) echo "test-first: release branch $branch exempt"; exit 0 ;; esac
if ! git rev-parse --verify -q "$base" >/dev/null; then
  echo "test-first: base $base not found; fetch it (git fetch origin main) or set TEST_FIRST_BASE" >&2
  exit 2
fi

trailers=$(git log --no-merges --format=%B "$base..HEAD" | grep -E '^[[:space:]]*Test-First:')
if grep -Eq '^[[:space:]]*Test-First: none \((pure move|config only)\)[[:space:]]*$' <<< "$trailers"; then
  echo "test-first: exempt by a Test-First: none trailer; fanind's review proves its reason"
  exit 0
fi
refused=$(head -n 1 <<< "$trailers")

# is_test_code <commit> <go file>: named as test code, imported by another directory's test and by no other
# .go file at the commit or HEAD. Any unreadable answer means production code.
is_test_code() {
  local c=$1 dir=${2%/*} src name root mod imp at rc
  if ! [[ ${dir##*/} =~ (test|testutil)$ ]]; then
    src=$(git show "$c:$2" 2>/dev/null) || return 1
    name=$(awk '$1 == "package" && !seen { print $2; seen = 1 }' <<< "$src")
    [[ $name =~ (test|testutil)$ ]] || return 1
  fi
  root=$dir
  until git cat-file -e "$c:${root:+$root/}go.mod" 2>/dev/null; do
    [ -n "$root" ] || return 1
    case $root in */*) root=${root%/*} ;; *) root= ;; esac
  done
  src=$(git show "$c:${root:+$root/}go.mod") || return 1
  mod=$(awk '$1 == "module" && !seen { gsub(/"/, "", $2); print $2; seen = 1 }' <<< "$src")
  [ -n "$mod" ] || return 1
  imp=${dir#"$root"}
  imp=$mod${imp:+/${imp#/}}
  local quoted=(-q -F -e "\"$imp\"" -e "\`$imp\`")
  local outside=(':(exclude)vendor' ':(exclude,glob)**/testdata/**')
  git grep "${quoted[@]}" "$c" -- '*_test.go' ":(exclude,glob)$dir/*_test.go" "${outside[@]}" || return 1
  for at in "$c" HEAD; do
    git grep "${quoted[@]}" "$at" -- '*.go' ':(exclude)*_test.go' "${outside[@]}"
    rc=$?
    [ "$rc" -eq 1 ] || return 1
  done
}

all_test_code() { # all_test_code <commit> <go files>
  local f
  while IFS= read -r f; do
    is_test_code "$1" "$f" || return 1
  done <<< "$2"
}

seen_test=0
for c in $(git rev-list --reverse --no-merges "$base..HEAD"); do
  subject=$(git log -1 --format=%s "$c")
  case $subject in "chore(deps)"*) continue ;; esac
  files=$(git diff-tree --no-commit-id --name-only -r "$c")
  prod=$(echo "$files" | grep -E '^(cmd|internal|pkg)/.*\.go$' | grep -v '_test\.go$')
  if [ -n "$prod" ] && [ "$seen_test" -eq 0 ]; then
    if ! all_test_code "$c" "$prod"; then
      echo "test-first: commit $(git rev-parse --short "$c") ($subject) changes production code before any _test.go commit." >&2
      if grep -Eq '^[[:space:]]*Test-First: none \(.*\)[[:space:]]*$' <<< "$refused"; then
        reason=$(sed -E 's/^[[:space:]]*Test-First: none \((.*)\)[[:space:]]*$/\1/' <<< "$refused")
        echo "  The trailer's reason \"$reason\" is not accepted; use pure move or config only, or commit the failing test first." >&2
      elif [ -n "$refused" ]; then
        echo "  The trailer \"$(sed -E 's/^[[:space:]]*//' <<< "$refused")\" is not of the form Test-First: none (<reason>)." >&2
      fi
      echo "  Commit the failing test first as its own test: commit, or add a 'Test-First: none (pure move)' or 'Test-First: none (config only)' trailer." >&2
      exit 1
    fi
    seen_test=1
  fi
  if echo "$files" | grep -Eq '_test\.go$'; then seen_test=1; fi
done
echo "test-first: ok"
