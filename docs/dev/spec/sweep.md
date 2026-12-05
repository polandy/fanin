# Worktree and log sweep

`internal/sweep` removes what a finished task leaves behind (SCENARIOS SW-1 to SW-5). The merge cleanup
(`internal/cleanup`, MG-7) still runs at once; the sweep catches what it kept (a dirty tree) and what cancel never
cleaned.

The reconcile pass's resource reaper (`internal/sched`, [sched spec](sched.md#resource-reaper-sw-6-to-sw-11), SW-6
to SW-11) removes what fanind registered in the `resources` table: a worktree of a `done` or `canceled` task in
the next pass, its run directories after the same 7 days. The sweep stays for the worktrees and run directories
created before the `resources` table existed; a resource it removes first counts as gone for the reaper.

## The sweep

`fanind` starts one `sweep.Sweeper` next to the scheduler, for the projects with `loop: fanin`. It runs at start and
every `sweep.Interval` (1 h) on the injected clock. A task is due when it is `done` or `canceled` and its row last
changed at least `sweep.RetainFor` (7 days) ago. The window is a constant, not config.

For each run of a due task:

1. The worktree (`sched.WorktreeOf`) is released through `worktree.Maker.Release` when its directory still exists.
   `Release` refuses a dirty tree (`ErrDirty`) and one whose HEAD `origin/<branch>` lacks after a fetch
   (`ErrUnpushed`); the sweep logs a warning with the path and leaves tree and branch. Any other failure is joined
   into the sweep's error, logged, and the next sweep tries again.
2. `runs/<run>/` (MCP config, settings, `result.json`) is removed, whatever happened to the worktree.

`failed` tasks are never due: they may be requeued and keep their tree.

## The backlog list

`fanin worktrees [PROJECT...]` needs `--config`. For each project it reads `git worktree list --porcelain`, skips the
project checkout and prints project, path, branch, task state (the task whose run names that worktree, else
`orphan`) and whether `HEAD` is an ancestor of the local `refs/remotes/origin/<branch>` (`yes`, `no`, `unknown`).
It runs git locally, fetches nothing (so `pushed` is as fresh as the last fetch) and deletes nothing: the backlog is
the owner's to clear.
