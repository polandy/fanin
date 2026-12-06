# Worktree and log sweep

fanind has no sweep of its own. The resource reaper (`internal/sched`, [sched spec](sched.md#resource-reaper-sw-6-to-sw-11),
SW-1 to SW-4, SW-6 to SW-11) removes what a finished task leaves behind, in the reconcile pass: the worktree and
branch of a `done` or `canceled` task in the next pass, its run directories after 7 days. `internal/sweep` is the
front end the owner reads it through.

## One removal path

Every removal of a worktree, review worktree or local branch is `worktree.Maker.Remove`, `RemoveDetached` or
`DeleteBranch`, reached through `sched.removeTree`. Three callers share it:

- the reaper pass (above);
- `sched.Remover`, the reaper's removal for callers outside the pass: `Release(project, kind, locator)` removes one
  registered resource and releases its row (SW-12); `ReleaseTask(project, task)` does so for the task's worktrees,
  then its branches, and keeps a branch whose worktree stayed (SW-13). Nothing registered is nil; a failure keeps the
  row open for the next pass.
- the callers of `Remover`: `internal/cleanup` after a merge (SW-13, MG-7: the remote branch is still deleted on the
  forge there) and `review`'s `clearLeftover` guard and `fanind`'s restart resume of a review (OC-38, RP-22, SW-15).

A review removes its own worktree when it ends (`git worktree remove --force`) and releases the row; one a restart
cut off is a registered leftover the first reaper pass removes (SW-15). A directory git does not list is deleted by
`RemoveDetached` after the prune.

## `fanin sweep`

`fanin --config DIR sweep` lists the open resources with a `last_error` (`sweep.Stuck`): project, kind, locator, task
and the error, per project in config order (SW-14). It reads the store read-only and deletes nothing; an unreadable
store is an error, never an empty list. `fanin sweep --now` calls `POST /api/v1/reap`: the scheduler sets its
reconcile time to now and runs one reaper pass at its next loop step (`sched.ReapTrigger`, SW-16). The pass keeps
its `ReapPerPass` budget.

## The backlog list

`fanin worktrees [PROJECT...]` needs `--config`. For each project it reads `git worktree list --porcelain`, skips the
project checkout and prints project, path, branch, task state (the task whose run names that worktree, else
`orphan`) and whether `HEAD` is an ancestor of the local `refs/remotes/origin/<branch>` (`yes`, `no`, `unknown`).
It runs git locally, fetches nothing (so `pushed` is as fresh as the last fetch) and deletes nothing. A worktree
created before the `resources` table existed has no row, so the reaper never removes it: the backlog is the owner's
to clear.
