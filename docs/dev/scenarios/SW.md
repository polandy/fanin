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

**SW-6**
- Given: fanind creates a worktree, a review worktree, a pane, a local branch or a run directory.
- Then: it registers the resource in the `resources` table before the creation. The reconcile pass removes the open
  resources of a `done` or `canceled` task (run directories once they are 7 days old), and the pane and review
  worktree of an ended run that is not the task's latest, and releases each row; a resource that is already gone
  counts as removed. `fanin_resources_open{kind}` counts the open rows.
- Source: arch review E03. Test: `internal/sched/reaper_test.go`, `internal/store/resource_test.go`,
  `internal/worktree/reap_test.go`, `internal/review/resource_test.go`, `internal/metrics/metrics_test.go`.
  Mark: CHANGES (new).

**SW-7**
- Given: a task that is running (or queued, gating, waiting).
- Then: the reaper scans its resources and leaves each one alone.
- Source: as SW-6. Test: `internal/sched/reaper_test.go`. Mark: CHANGES (new).

**SW-8**
- Given: a due resource whose removal fails for any reason other than a dirty worktree.
- Then: the row stays open with the error as `last_error`, a warning is logged, and the next pass tries again; the
  pass goes on with the other resources and never fails. Failed rows are retried after the ones never tried and
  rotate through the `ReapPerPass` budget, so more than `ReapPerPass` failing rows never keep a later due one.
- Source: as SW-6. Test: `internal/sched/reaper_test.go`, `internal/review/resource_test.go`. Mark: CHANGES (new).

**SW-9**
- Given: a due worktree with uncommitted files.
- Then: it stays with `last_error` `dirty`, and one `resource_kept` event naming the path is appended to the task's
  feed; later passes append no second one.
- Source: as SW-6. Test: `internal/sched/reaper_test.go`. Mark: CHANGES (new).

**SW-10**
- Given: the registration of a resource fails.
- Then: the resource is not created: a worker start fails before its run directory, worktree or pane exists, with a
  detail that names the kind; a review adds no worktree.
- Source: as SW-6. Test: `internal/sched/reaper_test.go`, `internal/review/resource_test.go`,
  `internal/store/resource_test.go`. Mark: CHANGES (new).

**SW-11**
- Given: an analysis run whose pane close failed after its report.
- Then: the pane row stays open and the next reconcile pass closes the pane and releases the row; a close of an agent
  herdr no longer knows counts as done.
- Source: as SW-6. Test: `internal/sched/reaper_test.go`, `internal/runtime/herdr/agent_test.go`. Mark: CHANGES (new).
