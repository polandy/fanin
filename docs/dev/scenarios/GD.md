## 34. Worker hooks

**GD-1**
- Given: a Claude worker runs a Bash command containing `git push` (not `--dry-run`).
- Then: the PreToolUse guard hook (matcher `Bash`, timeout `push_verify_timeout`, default 45m) makes fanind run the
  project's `verify` steps in the run's worktree first. Red, timeout or busy denies the push with the failing step
  and its log tail; a verify that cannot run, an unreadable head or a fanind that cannot be reached denies it too
  (fail closed). A project without `verify` steps, or a run without a worktree, is let through. A green head
  (same commit, same uncommitted state) is remembered per run and not verified twice.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `internal/report/hook_test.go`,
  `cmd/fanin/cmd_workerhook_test.go`, `internal/sched/hook_test.go`. Mark: CHANGES (new).

**GD-2**
- Given: a run has reported and its task has an open PR; the worker ends its turn.
- Then: the Stop hook refuses once, naming every unmet condition: uncommitted changes, unpushed commits (or no
  upstream), a branch behind its base (after `git fetch`), an unreadable git answer. The stop after the refusal
  (`stop_hook_active`) goes through. fanind's own review runs after the worker has ended, so it is not a Stop
  condition; a red review wakes the worker through the existing nudge.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `internal/report/hook_test.go`. Mark: CHANGES (new).

**GD-3**
- The run's Claude settings deny `git push` with a plain `--force` or `-f`, a push to
  `main` or `master`, `gh pr merge`, and edits to `CHANGELOG*`, lockfiles and the release-please manifest.
- Source: issue #175. Test: `internal/sched/deny_test.go`. Mark: CHANGES (new).

**GD-4**
- A `git commit` while the worktree is on the project's base branch is denied by the guard hook; an unreadable
  branch denies it too.
- Source: issue #175. Test: `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-5**
- A SessionStart hook injects the task, base branch, branch and open PR as session context.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `pkg/faninmcp/hook_test.go`. Mark: CHANGES (new).

**GD-6**
- Given: a Claude worker runs `git push` with `--force-with-lease` or `--force-if-includes`.
- Then: the guard hook lets it through (and runs the verify tier) only when every pushed branch is the task's own
  branch (`HEAD` and `refs/heads/` count as it); a lease push with no refspec, `--all`, `--mirror`, `--tags` or `--prune`
  is denied. `--force`, `-f` (also in a
  short-flag group), a `+refspec`, the base branch and any other branch are denied with the cause, before verify
  runs; an unreadable branch is a denial. `git rebase` is no longer denied. A rewritten head (the reviewed head no
  longer an ancestor) has no review status, so the gate is RED `no review` until fanind has reviewed it; the merge
  stays pinned to the head with `--match-head-commit`.
- Source: owner decision 2026-12-04, issue #389. Test: `internal/guard/guard_test.go`,
  `internal/gate/github_test.go`, `internal/sched/deny_test.go`. Mark: CHANGES (new).
