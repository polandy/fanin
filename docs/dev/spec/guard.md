# Push guard

The PreToolUse guard hook (`internal/guard`, SCENARIOS GD-1 to GD-16) answers a Bash command before it runs; the rules
that reach the verify tier live in `internal/verify`. See [worker-contract](worker-contract.md) for the hook wiring.

## Scope check before a push (GD-10)

A `git push` makes the guard call `verify.Service.Run`, the same call as `fanin_verify`. For a task with
`allowed_paths` it first runs, in the run's worktree:

    git diff --name-only --no-renames -z origin/<base>...HEAD

`--no-renames` lists a rename or move as its old and its new path and a deletion as its path, so each counts. The
paths go through `scope.Outside`, the matcher of the gate's `fanin/scope` ([gate](gate.md)): there is no second
implementation. `allowed_paths` is read from the task at each call, so `task scope --add` takes effect at the next
push.

- Paths outside the scope: the call answers `fail` at step `scope`, no verify step runs, and the guard denies the
  push. The text names every path and the two ways out: revert the change to that path, or report `blocked` with
  reason `needs_decision` naming the paths, after which the orchestrator widens the scope with `task scope --add`.
- In a project with `scope_mode: advise` the paths outside deny nothing, except the held ones (`scope.Held`, SC-65): the guard passes the push and adds their names to the
  session once per head ([gate](gate.md#scope-as-a-hint-scenarios-sc-57-to-sc-64), SC-57).
- No `allowed_paths`: no check and no git call. A project without `verify` steps is still checked.
- A diff that cannot be read is an error, never a verdict; the guard denies the push (fail closed).
- The gate lists only the new path of a renamed file on the forge; the guard is the stricter side and also counts the
  old path.

## Test-first order before a push (GD-13 to GD-15)

Before the merge check and the verify tier, a push of the task branch gets the test-first order of its commits
`origin/<base>..<pushed head>`. `review.PushOrder` computes it with the code of the review's fact
([review](review.md), OC-60, OC-61, OC-70, OC-71): there is no second implementation. The order of the whole branch
counts, so a push that only adds commits to a broken, already pushed history is refused too.

- Which projects: those whose review states the order, so every project on a GitHub forge. A project on another forge
  is not checked, since fanind reviews GitHub projects only.
- Which push: one that sends the task's branch (the current branch before the task has one). The pushed head is the
  source of that refspec, and `HEAD` without a refspec or with one the shell expands (`"$BRANCH"`). A push to another
  branch (such as `assets/...`), of tags only (`--tags` without a refspec, or a named tag) or a deletion is not
  checked.
- Broken: the push is denied with the first commit that changes source before any test-only commit, the files of that
  commit (at most 30), and the fix:

      fanin: push denied, the test-first order is broken: commit <sha> changes source before any test-only commit; its files: <files>
      Fix: put the failing tests in a commit of their own before it; a rewrite of your own task branch is pushed with --force-with-lease, as a command of its own after the rewrite:
      git push --force-with-lease origin <branch>

- No order needed: docs only, tests only, a merge from the base, and a branch without commits above its base (it
  changes nothing) pass. So does a branch whose changed files (`git diff --name-only -z origin/<base>...<head>`) all
  match `review_skip_paths`, since such a PR gets no review (OC-17).
- An order that cannot be computed (unreadable branch, head, commits or changed files, a `review_skip_paths` pattern
  that is no pattern, a forge that is not configured) denies the push with the cause (fail closed). An unreadable
  import graph keeps the strict order, as in the review.
- Limits: the hook runs before the command, so a commit or rewrite chained with the push in one command is not seen,
  and `fanin_push` does not run this check; the review states the order for those heads. An owner waiver of the order
  is free text that only the review reads, so it does not lift this check.

## Files that need the owner's go (GD-16)

A push that passes every check above goes through and may carry a note: the files of the branch the gate will hold for
the owner in every project ([fixed protected paths](gate.md#fixed-protected-paths-scenarios-ql-57-to-ql-61-sc-66) and the
owner-path list file), with the advice to put them into a PR of their own so the rest merges without waiting.

- `verify.Service.OwnerHint` reads `git diff -M` (with fixed `a/` and `b/` prefixes, whatever the repo's git config says) of `origin/<base>...HEAD` in the run's worktree and asks
  `gate.ProtectedNeedingGo`, the gate's own rule. It also runs for a task without `allowed_paths` and a project without
  `verify` steps. Files only `quality.guard_paths` or the owner-path list names are not in the note.
- `git push`: the guard answers with `HookAnswer.Context`, which the hook prints as `additionalContext` of `PreToolUse`
  without a permission decision. `fanin_push`: `PushAnswer.note`, which the tool prints below the PR. Both carry the names
  of files outside an advisory scope (SC-57) first, joined by `faninmcp.JoinNotes`.
- The note never denies a push; the gate is what holds the merge. A diff that cannot be read is said in the note
  (`cannot tell whether this push needs the owner's go`), never left out.
- A head the guard already passed is not noted again. A worker host with a `fanin` below protocol 6 shows no note.
