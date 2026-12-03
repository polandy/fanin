## 30. PR hygiene

fanind repairs in Go what needs no judgement before any review or nudge; no LLM call is made
([spec](spec/gate.md#pr-hygiene-scenarios-ph-1-to-ph-4)).

**PH-1**
- Given: a reported PR head whose title fails `<type>[(scope)][!]: <subject>` with a Conventional Commit type.
- Then: fanind sets the title to the task title (kept when it already matches, else `<type>: <task title>` with the
  type of the head branch, `feat` by default), reads the PR again and gates it; no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `internal/forge/github/write_test.go`, `internal/forge/gitea/write_test.go`. Mark: CHANGES (new).

**PH-2**
- Given: a reported PR head whose branch is behind `origin/<base>` and has a worktree.
- Then: fanind merges `origin/<base>` into that worktree, pushes the branch, reads the PR again and runs the scope
  check and the gate on the new head. A current branch, or one without a worktree, is left alone.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`,
  `cmd/fanind/scope_test.go`. Mark: CHANGES (new).

**PH-3**
- Given: the base does not merge cleanly into the branch, or the merge fails for another reason.
- Then: a conflict is aborted (`git merge --abort`) and nothing is pushed; the gate reads `CONFLICTING` and sends the
  one conflict nudge (CF-1, CF-2). Any other merge failure is an error that asks the owner.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-4**
- Given: the push of the merged base is refused, or the title or the fetch fails.
- Then: the failure is reported once (the task needs the owner, with the git or forge error) and is never retried:
  the head is not gated and no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).
