# Push guard

The PreToolUse guard hook (`internal/guard`, SCENARIOS GD-1 to GD-10) answers a Bash command before it runs; the rules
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
- No `allowed_paths`: no check and no git call. A project without `verify` steps is still checked.
- A diff that cannot be read is an error, never a verdict; the guard denies the push (fail closed).
- The gate lists only the new path of a renamed file on the forge; the guard is the stricter side and also counts the
  old path.
