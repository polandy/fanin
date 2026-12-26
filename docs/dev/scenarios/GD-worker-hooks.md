## Worker hooks

**GD-1**
- Given: a Claude worker runs a Bash command containing `git push` (not `--dry-run`).
- Then: the PreToolUse guard hook (matcher `Bash`, timeout `push_verify_timeout`, default 45m) makes fanind run the
  project's `verify` steps in the run's worktree first. Red, timeout or busy denies the push with the failing step
  and its log tail; a verify that cannot run, an unreadable head or a fanind that cannot be reached denies it too
  (fail closed). A project without `verify` steps, or a run without a worktree, is let through. A green head
  (same commit, same uncommitted state) is remembered per run and not verified twice. The scope check of GD-10 runs
  before the steps.
- Source: issue #175. Test: `internal/guard/guard_test.go`, `internal/report/hook_test.go`,
  `cmd/fanin/cmd_workerhook_test.go`, `internal/sched/hook_test.go`. Mark: CHANGES (new).

**GD-2**
- Given: a run has reported and its task has an open PR; the worker ends its turn.
- Then: the Stop hook refuses once, naming every unmet condition: uncommitted changes, unpushed commits (or no
  upstream; on a worker host see RH-40), a branch behind its base (after `git fetch`; see GD-9), an unreadable git answer. The stop after the refusal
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
  runs; an unreadable branch is a denial. The denial of a plain force or of a lease push without an explicit
  own-branch refspec ends with the ready-to-run command for the own branch (`git push --force-with-lease origin <branch>`),
  and the worker prompt states that command and that rebasing the own branch is allowed. `git rebase` is no longer denied. A rewritten head (the reviewed head no
  longer an ancestor) has no review status, so the gate is RED `no review` until fanind has reviewed it; the merge
  stays pinned to the head with `--match-head-commit`.
- Source: owner decision 2026-12-04, issue #389, task fanin-436. Test: `internal/guard/guard_test.go`,
  `internal/gate/github_test.go`, `internal/sched/deny_test.go`, `internal/prompt/prompt_test.go`. Mark: CHANGES (new).

**GD-7**
- Given: a Claude worker runs `git commit` with a `-m`/`--message` (also a heredoc `-m "$(cat <<'EOF' ...)"`) whose
  subject, the first line, is not a Conventional Commit title (`<type>[(scope)][!]: <subject>`, the types of PR hygiene).
- Then: the guard hook denies the commit and tells the worker to commit again with a title in that form, or to fix an
  unpushed commit with `git commit --amend` before pushing. `git commit --amend -m "<conventional title>"` and a
  commit whose message is not given inline (`-F`, `-C`, `--no-edit`, the editor) pass.
- Source: issue #409. Test: `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-8**
- Given: a Claude worker runs `git commit` in a project whose tree tracks `scripts/check-private-data.sh`.
- Then: the guard hook runs `scripts/check-private-data.sh --staged` (with `--all` for `-a`) in the worktree. A hit
  denies the commit with the hits and the instruction to fix them before pushing, with `git commit --amend` for an
  unpushed commit, so no later commit has to repair history. A scan that cannot run, or a lookup of the script that
  fails other than by its absence, denies too (fail closed); a project without the script is not scanned.
- Source: issue #409. Test: `internal/guard/guard_test.go`, `scripts/test-checks.sh`. Mark: CHANGES (new).

**GD-9**
- Given: a run with an open PR stops while its branch is behind `origin/<base>`, and the project's
  `stop_requires_base` is `overlap` (the default).
- Then: the stop is refused only when the forge reports the PR `CONFLICTING`, or `git diff --name-only --no-renames
  <merge-base>..origin/<base>` intersects the files the PR changes. A PR with disjoint files may stop while behind. An
  unreadable git or forge answer refuses (fail closed), as does a guard without a forge reader. `stop_requires_base:
  always` refuses every behind branch, as before.
- Source: owner task fanin-553. Test: `internal/guard/guard_test.go`, `internal/config/config_test.go`. Mark: CHANGES (new).

**GD-10**
- Given: a task has `allowed_paths` and a Claude worker pushes, or calls `fanin_verify`.
- Then: before the verify steps, fanind lists `git diff --name-only --no-renames -z origin/<base>...HEAD` in the
  worktree and compares each path with the task's `allowed_paths` (read at that moment, so a scope widened with
  `task scope --add` applies without a restart) through `scope.Outside`, the matcher of `fanin/scope`. A path outside
  the scope fails the call at step `scope` and denies the push; the text lists each path and the two ways out: revert
  the change to it, or report `blocked` with reason `needs_decision` and `widen_paths` naming the paths (SC-9). A
  rename or move counts by its old and its new path, a deletion by its path. A task without `allowed_paths` is not checked; a project without `verify`
  steps is still checked; a diff that cannot be read is an error and denies the push (fail closed).
- Source: owner task fanin-562. Test: `internal/verify/verify_test.go`, `internal/guard/guard_test.go`. Mark: CHANGES (C-LOOP).

**GD-11**
- Given: a Claude worker runs a Bash command that makes a symbolic link (`ln -s`, `-sf`, `--symbolic`) whose link is a
  dependency dir (`node_modules`, `bower_components`, `.venv`, `venv`, `__pypackages__`) and whose target leads outside
  its worktree (an absolute path elsewhere, a relative path above the tree, `~` or a variable).
- Then: the call is denied; the reason tells the worker to run the project's install command (e.g. `npm ci`) in the
  worktree instead. A link inside the worktree, a link of any other name, a hard link and a project that is not
  configured (fail closed) are handled as before / denied as for any guarded command.
- Source: owner task fanin-814. Test: `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-12**
- Given: a Claude worker pushes from a worktree whose tracked files hold conflict markers or whose head merge dropped
  a file the branch added.
- Then: the push is denied before the verify tier runs, the reason names the file (and line); a check that cannot run
  denies too (fail closed).
- Source: owner task fanin-829. Test: `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-13**
- Given: a Claude worker of a project whose review states the test-first order (a GitHub project) pushes its task
  branch, and the first commit of `origin/<base>..<pushed head>` that changes source has no test-only commit before it.
- Then: the push is denied before the verify tier runs. The reason names that commit, its files and the fix (the
  failing tests in a commit of their own before it, the rewrite pushed with `--force-with-lease`), and says that `fanin_push`
  refuses the same commits (RH-22). A push that only
  adds commits to such a history is denied the same way. With a test-only commit first the push goes on to verify.
- Source: owner task fanin-1554. Test: `internal/guard/guard_test.go`, `internal/review/pushorder_test.go`. Mark: CHANGES (new).

**GD-14**
- Given: as GD-13, but the branch changes docs only or tests only, merges the base, has no commit of its own or
  changes only `review_skip_paths`; or the project is not on GitHub; or the push sends another branch, tags only
  (a named tag, or `--tags` without a refspec) or a deletion.
- Then: the test-first order does not deny the push; the verify tier runs as before.
- Source: owner task fanin-1554. Test: `internal/guard/guard_test.go`, `internal/review/pushorder_test.go`. Mark: CHANGES (new).

**GD-15**
- Given: as GD-13, but the order cannot be computed: the branch, the pushed head, the commits or the changed files
  cannot be read, a `review_skip_paths` pattern is invalid or the project's forge is not configured.
- Then: the push is denied with the cause (fail closed), never let through.
- Source: owner task fanin-1554. Test: `internal/guard/guard_test.go`, `internal/review/pushorder_test.go`. Mark: CHANGES (new).

**GD-16**
- Given: as GD-13, but the first commit that changes source carries the line `Test-First: none (pure move)` in column 0
  of its own message, and the proof of OC-74 holds for the diff of that commit against its parent.
- Then: that commit alone is left out of the order, and the order is judged again on the rest. The push is denied, with
  the reason the trailer does not count, for any other reason (`pure refactor`, `config only`), a trailer in another
  commit, a proof that fails, a file that does not parse and a diff that lacks a source file of the commit, a diff line that is no change (a context line from `diff.interHunkContext`) and
  a trailer text planted in the message of another commit; also for an
  unproved source commit beside a proved one, and for `chore(deps)` and `ci` commits, which have no exemption. Messages,
  a diff or a file that cannot be read deny the push with the cause (fail closed).
- Source: owner task fanin-1610. Test: `internal/review/pushorder_exempt_test.go`,
  `internal/review/pushorder_integration_test.go`, `internal/guard/guard_test.go`. Mark: CHANGES (new).

**GD-17**
- Given: a worker pushes (`git push` or `fanin_push`) a branch whose diff holds files the gate holds for the owner in
  every project (QL-63); its task may have no `allowed_paths` and its project no `verify` steps.
- Then: the push goes through, and the worker is told which files need the owner's go and to put them into a PR of their
  own, after the names of files outside an advisory scope (SC-57), if any. Without such a file nothing is said. A diff that
  cannot be read is said, never left out.
- Source: owner task fanin-1745. Test: `internal/verify/hint_test.go`, `internal/guard/guard_test.go`,
  `cmd/fanind/push_test.go`. Mark: CHANGES (new).
