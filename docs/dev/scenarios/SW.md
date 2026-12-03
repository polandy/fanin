## 35. Worktree and log sweep

fanind removes what a finished task leaves behind a week later ([spec](spec/sweep.md)).

**SW-1**
- Given: a `done` or `canceled` task whose last change is at least 7 days old and whose worktree is clean and fully
  pushed.
- Then: the hourly sweep removes the worktree and its local branch.
- Source: owner decision 9 of the project-potential report of 2026-12-02. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-2**
- Given: a task that is younger than 7 days, or not `done` or `canceled`.
- Then: its worktree and logs stay.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-3**
- Given: a due worktree that is dirty or has commits origin lacks.
- Then: it stays, with a warning that names the path; the other due worktrees are still swept. Any other failure is
  returned after the remaining ones were tried.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-4**
- Given: a due task with run directories (`runs/<run>/`: MCP config, settings, `result.json`).
- Then: the sweep removes them, whatever became of the worktree.
- Source: as SW-1. Test: `internal/sweep/sweep_test.go`. Mark: CHANGES (new).

**SW-5**
- `fanin worktrees` lists every linked worktree of each configured project: path, branch, task state (`orphan` when no
  task owns it) and whether HEAD is pushed (`yes`, `no`, or `unknown` when git cannot tell). It deletes nothing.
- Source: as SW-1. Test: `internal/sweep/backlog_test.go`, `cmd/fanin/cmd_worktrees_test.go`. Mark: CHANGES (new).
