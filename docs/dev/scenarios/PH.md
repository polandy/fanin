## 30. PR hygiene

fanind repairs in Go what needs no judgement before any review or nudge; no LLM call is made
([spec](spec/gate.md#pr-hygiene-scenarios-ph-1-to-ph-7)).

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
  one conflict nudge (CF-1, CF-2), confirmed first (CF-5, CF-6). Any other merge failure is an error that asks the owner.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-4**
- Given: the push of the merged base is refused twice (PH-7), or the title or the fetch fails.
- Then: the failure is reported once (the task needs the owner, with the git or forge error): the head is not gated
  and no worker is nudged.
- Source: owner addition 2026-11-30. Test: `internal/hygiene/hygiene_test.go`, `internal/sched/hygiene_test.go`.
  Mark: CHANGES (new).

**PH-5**
- Given: a PR whose remote head lacks `origin/<base>`, and a local branch that is behind the remote head or has
  commits it lacks; the PR may be continued by a task other than the one that opened it.
- Then: hygiene works in the worktree of the task that owns the PR now, fetches the branch, merges the remote head
  into the local branch (fast-forward when possible; never a reset or rebase) and only then merges `origin/<base>`
  and pushes. A conflict with the remote head is aborted like PH-3.
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-6**
- Given: `origin/<base>` is already an ancestor of the remote head.
- Then: hygiene does nothing: no merge, no push, no owner question.
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-7**
- Given: the push of the merged branch is rejected (non-fast-forward).
- Then: hygiene fetches again and repeats the sync once; a retry that finds the base already in the remote head is
  no error, and a second refusal is `ErrPush` (PH-4).
- Source: owner, honeycomb #526 (2026-12-04). Test: `internal/hygiene/hygiene_test.go`. Mark: CHANGES (new).

**PH-8**
- Given: a hygiene repair fails (typically the fetch: the owner merged the PR and the forge deleted the head branch).
- Then: fanind reads the PR once more. A merged PR ends the task like fanind's own merge, with `merged outside
  fanind: #<n>` (a `merged` event, the PR head as `head`, the post-merge hook once, clean-up); no owner question is
  asked. A closed unmerged or unreadable PR keeps PH-4: one `PR hygiene #<n>: …` question.
- Source: owner, 2026-12-07. Test: `internal/sched/hygiene_test.go`. Mark: CHANGES (new).
