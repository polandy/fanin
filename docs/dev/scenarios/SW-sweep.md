## Worktree and log sweep

fanind's reaper removes what a finished task leaves behind; `fanin sweep` shows what it could not remove ([spec](spec/sweep.md)).

**SW-1**
- Given: a `done` or `canceled` task whose worktree is clean and fully pushed.
- Then: the next reaper pass removes the worktree and its local branch; no separate sweep exists.
- Source: owner decision 9 of the project-potential report of 2026-12-02, arch review E03. Test:
  `internal/sched/reaper_test.go`. Mark: CHANGES (new).

**SW-2**
- Given: a task that is `running`, `queued`, `gating` or `waiting`, or a `done` or `canceled` task younger than 7 days
  with run directories.
- Then: its worktree and branch go with the first pass after it ends, its run directories only 7 days after its last
  change; a task still in flight keeps everything.
- Source: as SW-1. Test: `internal/sched/reaper_test.go`. Mark: CHANGES (new).

**SW-3**
- Given: a due worktree that is dirty or has commits origin lacks.
- Then: it stays with `last_error`, and the other due resources are still removed; the next pass tries again.
- Source: as SW-1. Test: `internal/sched/reaper_test.go`, `internal/worktree/reap_test.go`. Mark: CHANGES (new).

**SW-4**
- Given: a due task with run directories (`runs/<run>/`: MCP config, settings, `result.json`).
- Then: the reaper removes them once the task is 7 days old, whatever became of the worktree.
- Source: as SW-1. Test: `internal/sched/reaper_test.go`. Mark: CHANGES (new).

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
- Then: the row stays open with the error as `last_error`, a warning is logged, and a later pass tries again (SW-27);
  the pass goes on with the other resources and never fails. Failed rows are retried after the ones never tried and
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

**SW-12**
- Given: a registered worktree, review worktree or local branch.
- Then: `sched.Remover.Release` removes it through the reaper's removal function and releases the row. A locator
  nothing registered is left alone. A failed removal is an error and the row stays open for the next pass. A kind that
  is no worktree or branch is `ErrBadLocator`.
- Source: arch review E03. Test: `internal/sched/remover_test.go`. Mark: CHANGES (new).

**SW-13**
- Given: a merge of a task's PR.
- Then: the cleanup releases the task's worktree, then its local branch, through the reaper's removal function; the
  remote branch is deleted on the forge. A dirty worktree stays with its branch and the failure is logged; the merge
  record stands and the reaper keeps the row.
- Source: as SW-12. Test: `internal/sched/remover_test.go`, `internal/cleanup/cleanup_test.go`. Mark: CHANGES (new).

**SW-14**
- Given: an open resource with `last_error`.
- Then: `fanin sweep` lists it with project, kind, locator, task and error; none stuck prints that, and an unreadable
  store is an error. `fanin sweep` needs `--config` and deletes nothing.
- Source: as SW-12. Test: `internal/sweep/stuck_test.go`, `cmd/fanin/cmd_sweep_test.go`. Mark: CHANGES (new).

**SW-15**
- Given: a review worktree registered before a restart, whose review never released it.
- Then: the first reaper pass after the start removes it and releases the row; fanind no longer sweeps review
  worktrees itself.
- Source: as SW-12. Test: `internal/sched/remover_test.go`. Mark: CHANGES (new).

**SW-16**
- Given: `fanin sweep --now`.
- Then: `POST /api/v1/reap` makes the scheduler run one reaper pass at its next loop step instead of at the next
  reconcile; requests made before it looks are one pass. Without a daemon it is an error, without a reaper trigger the
  route answers 500.
- Source: as SW-12. Test: `internal/api/reap_route_test.go`, `internal/sched/remover_test.go`,
  `cmd/fanin/cmd_sweep_test.go`. Mark: CHANGES (new).

**SW-17**
- Given: a finished task's worktree that git has unregistered but whose directory is still there (a container wrote
  root-owned files into it), or one `git worktree remove` could not delete.
- Then: `Remove` and `RemoveDetached` check the path is gone: a leftover git no longer lists is deleted; one that cannot
  be deleted is `ErrLeftover` naming the path and the fix, never nil. The reaper keeps the row with that error and
  appends one `resource_kept` event. `fanin worktrees` lists such a directory of `worktree_dir` with branch
  `(leftover)`.
- Source: owner rule: every worktree is deleted as soon as its task is done. Test: `internal/worktree/reap_test.go`,
  `internal/sweep/backlog_test.go`. Mark: CHANGES (new).

**SW-18**
- Given: a project with `worktree_dir`, on every reconcile pass (so after each terminal task transition and at the
  first pass after start-up).
- Then: each directory there named like the project's worktrees that a done or canceled task owns (`worktree.Owns`) is
  removed through `Remove`. A directory no task owns is never removed; one `resource_kept` event `skipped: not
  owned` names it, once. A directory of an open or failed task stays; a dirty
  or unpushed one stays and one `resource_kept` event per distinct failure names it. A project without `worktree_dir`
  is not swept. Only this host's directory is swept, for tasks that ran here; one whose task is kept on another host
  stays (LD-14).
- Source: as SW-17. Test: `internal/sched/sweep_trees_test.go`. Mark: CHANGES (new).

**SW-19**
- Given: a `docker run` that mounts the checkout in a script or the Makefile.
- Then: `scripts/check-docker-user.sh` (in `make ci-checks`) fails unless it passes `--user`, so no container leaves
  root-owned files in a worktree; `scripts/ci-ui.sh` runs as the caller's uid:gid with `HOME=/tmp`.
- Source: as SW-17. Test: `scripts/test-checks.sh`. Mark: CHANGES (new).

**SW-20**
- Given: a task with a run whose pane tail was written to its run directory ends `done` or `canceled`.
- Then: the reaper removes the run directory `RunDirRetain` after the task's last change, and the tail goes with it;
  the store holds no tail of the run.
- Source: owner task fanin-750 (2026-12-14). Test: `internal/sched/runtail_test.go`. Mark: NEW.

**SW-21**
- Given: a branch `wip/<task>` on the project's origin whose task is `done`, `canceled`, superseded, or `failed` with no
  automatic resume armed, with no live run.
- Then: the reaper pass deletes the branch and appends one `wip_branch_deleted` event (a branch already gone records
  nothing). An open PR on the branch, an open task that continues it (`branch: wip/<task>`), a `paused` or `needs_owner`
  task, or a branch of no known task (logged once) keeps it. An unreadable branch or PR list deletes nothing; a failed
  delete is logged and appends one `resource_kept` event per distinct error; a later pass tries again (SW-27). No forge call
  runs on the scheduler loop (WD-26). One pass deletes at most `ReapPerPass` branches per project, counted after those
  with an open PR are left out. The open PR list is read only when a branch is due.
- Source: owner task fanin-1127 (2026-12-21): a replaced task's wip branch stayed on the forge. Test:
  `internal/sched/sweep_wip_test.go`, `cmd/fanind/wipheads_test.go`. Mark: NEW.

**SW-22**
- Given: a run with a temp directory (SP-39), on a reconcile pass.
- Then: once its worker is closed, no review or verify of its task runs, and its task is `done`, `canceled` or `failed` or
  a newer run replaced it, the directory is removed, read-only directories in it included. The one of a live run and of a
  paused run stays. A failed removal is logged with the path, changes no task and is tried again by the next sweep.
- Source: owner task fanin-1238 (2026-12-22). Test: `internal/sched/run_temp_test.go`, `internal/runtime/runtmp/runtmp_test.go`,
  `internal/runtime/runtmp/remote_integration_test.go`. Mark: NEW.

**SW-23**
- Given: fanind starts, or 24 h have passed since the last sweep.
- Then: every directory below the run temp root whose run the store does not know, or that is due under SW-22, is removed;
  a live run's stays. A symlink, a file, a name that is no run ID or another user's directory is never removed and is
  logged once. Nothing goes by age, nothing outside the root is touched, an unreadable root or store removes nothing, and
  a drain starts no sweep.
- Source: as SW-22. Test: `internal/sched/run_temp_test.go`, `internal/runtime/runtmp/runtmp_test.go`,
  `internal/runtime/runtmp/remote_integration_test.go`. Mark: NEW.

**SW-24**
- Given: the render fixture made its runs and its state directory.
- Then: `Fixture.Close` removes both and a second `Close` is no error; the fixture command closes it on a normal end and on
  SIGTERM or SIGINT.
- Source: as SW-22. Test: `internal/api/renderfixture/close_test.go`,
  `internal/api/renderfixture/close_integration_test.go`. Mark: NEW.

**SW-25**
- Given: a removal of the reaper or of its `worktree_dir` sweep that hangs, or that waits for the lock of a clone in
  which another git call hangs (`runtime.SerialiseGit`).
- Then: the loop goes on: a second task that reports its PR meanwhile reaches its gate. The loop only picks what is due
  and records the outcome; every git, remote shell, terminal stop and file removal runs off it, one at a time. A pass
  that still runs is not started again.
- Source: owner task fanin-1737 (2026-12-25): a reconcile step held the loop for up to 508 s. Test:
  `internal/sched/reap_pass_test.go`, `internal/sched/loopguard_test.go`. Mark: NEW.

**SW-26**
- Given: a running reaper pass, and a task whose resource it still has to remove, or removes right now.
- Then: the loop reads the resource and its task again right before each removal; one released meanwhile, or whose task
  started again, stays. A start of the task, or one that uses the same worktree or branch, waits until the removal in
  flight is recorded, then prepares its worktree; a run that ended meanwhile is not started. Every review of one PR uses
  the same path, so a review waits for the removal of a review worktree of its project, and a review worktree stays while
  a review of its task, or of one that replaced it directly or through others, is in flight.
- Source: as SW-25. Test: `internal/sched/reap_pass_test.go`. Mark: NEW.

**SW-27**
- Given: a removal (resource, `worktree_dir` directory or wip branch) that fails again and again.
- Then: it is tried again after a pause that starts at `ReconcileEvery` and doubles up to `ReapRetryMax` (1 h). The same
  failure of the same resource is logged once, when it appears or changes. A resource never tried yet, or registered
  again, waits for no pause; one kept `unreachable` is tried at the first pass after its host is `up` (RH-27). The
  pauses are kept in memory: a restart tries everything again.
- Source: as SW-25. Test: `internal/sched/reap_pass_test.go`, `internal/sched/sweep_wip_test.go`. Mark: NEW.

**SW-28**
- Given: `fanin sweep --now` (SW-16) while failed removals wait for their pause.
- Then: the pass tries them at once, within its `ReapPerPass` budget. A request made while a pass runs starts one more
  pass after it.
- Source: as SW-25. Test: `internal/sched/reap_pass_test.go`. Mark: NEW.

**SW-29**
- Given: a stop of fanind while a reaper pass runs.
- Then: the stop waits for the removal in flight, records it and starts no other; the drain deadline cuts it, and its row
  stays open for the next start.
- Source: as SW-25. Test: `internal/sched/reap_pass_test.go`. Mark: NEW.
