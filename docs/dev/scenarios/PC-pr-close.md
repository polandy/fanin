## PR close of ended tasks

A task that ends without a merge leaves no open PR behind ([spec](../spec/forge.md#closing-the-pr-of-an-ended-task-scenarios-pc-1-to-pc-5)).

**PC-1**
- Given: a task with an open PR is cancelled with a replacement.
- Then: fanind closes the PR with a comment that names the task, how it ended, the reason and the replacement; the
  branch stays. A close the forge refuses is logged and the cancel stands.
- Source: owner addition 2026-12-13. Test: `internal/prclose/prclose_test.go`, `internal/forge/github/write_test.go`,
  `internal/forge/gitea/write_test.go`. Mark: CHANGES (new).

**PC-2**
- Given: a cancelled or failed task with an open PR is superseded by another task (owner or fanind).
- Then: the next sweep closes the PR with a comment that names the replacement.
- Source: owner addition 2026-12-13. Test: `internal/prclose/prclose_test.go`. Mark: CHANGES (new).

**PC-3**
- Given: a task with an open PR is cancelled as a duplicate, without a replacement.
- Then: the PR is closed with a comment that names the reason and no replacement.
- Source: owner addition 2026-12-13. Test: `internal/prclose/prclose_test.go`. Mark: CHANGES (new).

**PC-4**
- Given: open PRs whose tasks ended before this change, a live task's PR and a PR no task owns.
- Then: the periodic sweep (at start and every 10 minutes) closes only the PRs of ended tasks. A report-only sweep
  lists them and closes none. A project without an ended task makes no forge call. An unreadable forge is an error, never a verdict.
- Source: owner addition 2026-12-13. Test: `internal/prclose/prclose_test.go`. Mark: CHANGES (new).

**PC-5**
- Given: the replacement of the ended task has the same PR number or the same branch.
- Then: the PR stays open.
- Source: owner addition 2026-12-13. Test: `internal/prclose/prclose_test.go`. Mark: CHANGES (new).
