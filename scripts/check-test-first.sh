#!/usr/bin/env bash
# Test first: on origin/main..HEAD the first commit touching production Go code
# (cmd/, internal/, pkg/) must come after a commit touching a _test.go file.
# Exempt: release branches, chore(deps) commits, and a `Test-First: none (<reason>)` trailer.
set -uo pipefail

base=${TEST_FIRST_BASE:-origin/main}
branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null)
[ "$branch" = HEAD ] && branch=${GITHUB_HEAD_REF:-HEAD}
case $branch in release-please--* | release/*) echo "test-first: release branch $branch exempt"; exit 0 ;; esac
if ! git rev-parse --verify -q "$base" >/dev/null; then
  echo "test-first: base $base not found; fetch it (git fetch origin main) or set TEST_FIRST_BASE" >&2
  exit 2
fi

if git log --no-merges --format=%B "$base..HEAD" | grep -Eq '^Test-First: none \([^)]+\)[[:space:]]*$'; then
  echo "test-first: exempt by a Test-First: none trailer"
  exit 0
fi

seen_test=0
for c in $(git rev-list --reverse --no-merges "$base..HEAD"); do
  subject=$(git log -1 --format=%s "$c")
  case $subject in "chore(deps)"*) continue ;; esac
  files=$(git diff-tree --no-commit-id --name-only -r "$c")
  if echo "$files" | grep -Eq '^(cmd|internal|pkg)/.*\.go$' && echo "$files" | grep -E '^(cmd|internal|pkg)/.*\.go$' | grep -vq '_test\.go$'; then
    if [ "$seen_test" -eq 0 ]; then
      echo "test-first: commit $(git rev-parse --short "$c") ($subject) changes production code before any _test.go commit." >&2
      echo "  Commit the failing test first as its own test: commit, or add a 'Test-First: none (<reason>)' trailer for a pure refactor." >&2
      exit 1
    fi
  fi
  if echo "$files" | grep -Eq '_test\.go$'; then seen_test=1; fi
done
echo "test-first: ok"
