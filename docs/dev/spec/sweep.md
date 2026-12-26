# Worktree and log sweep

fanind has no sweep of its own. The resource reaper (`internal/sched`, [sched spec](sched-reconcile.md#resource-reaper-sw-6-to-sw-11),
SW-1 to SW-4, SW-6 to SW-11, SW-17 to SW-19, SW-25 to SW-29) removes what a finished task leaves behind, in the reconcile pass: the worktree and
branch of a `done` or `canceled` task in the next pass, its run directories after 7 days, with the pane tail
`tail.txt` in them (SW-20). `internal/sweep` is the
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

## Directory check and `worktree_dir` sweep

`Maker.Remove` and `RemoveDetached` end by checking the path is gone (SW-17): a directory git no longer lists, or one
`git worktree remove` unregistered but could not delete, is deleted with `os.RemoveAll`; if that fails the error is
`worktree.ErrLeftover` naming the path and the fix, never nil. `reapFailed` keeps the row and appends one
`resource_kept` event for it. `fanin worktrees` also lists a leftover directory of `worktree_dir` with branch
`(leftover)`.

Every reaper pass then sweeps each project's `worktree_dir` (`sched.sweepTrees`, SW-18; nothing without
`worktree_dir`). A directory named `<repo>-...` that a done or canceled task owns (`worktree.Owns` against each task's
`worktree.Prefix`; open and failed tasks keep theirs) goes through `Remove`, so a dirty worktree
or one with unpushed commits stays, is reported once per distinct failure as `resource_kept` and tried again with a growing
pause (SW-27). The directories are read and removed off the loop (SW-25). A directory no task
owns (another tool's or agent's worktree) is never removed, whatever its state: one `resource_kept` event reports
`skipped: not owned` once (`sched.ErrNotOwned`). A longer repo name of
another project (`alpha-web-` against `alpha-`) is never swept as `alpha`'s.

`scripts/ci-ui.sh` runs its Playwright container with `--user "$(id -u):$(id -g)"` and `HOME=/tmp`;
`scripts/check-docker-user.sh` fails the CI mirror for any `docker run` mounting the checkout without `--user` (SW-19).

## The wip branch on the forge

A canceled task's unpushed work goes to `wip/<task>` (SP-36). Such a branch is a snapshot of the tree at save time, so
taking it up later reverts what merged since, and CI scans the history of every remote branch. Each reaper pass
(`sched.sweepWip`, SW-21) therefore lists the `wip/` branches on the project's origin through `WipForge` (nil leaves
them), so it also covers branches left from before the rule. It deletes `wip/<task>` when the task is `done`,
`canceled`, superseded, or `failed` with no automatic resume armed. The branch stays while a run of the task is live,
its salvage push is running, an open PR has it as head, or an open task continues it (`branch: wip/<task>`); a
`paused` or `needs_owner` task is open. A branch of no known task stays and is logged once per start. The pass asks the
forge for the open PR list only when a branch is due for deletion; the limit per pass counts after the branches with an
open PR are left out.

The rule covers a task canceled without a replacement too: the work SP-36 pushed for it is deleted on the next pass. A
replacement that continues the branch keeps it. The worker prompt tells every worker never to push to a `wip/<task>` branch it did not
create in this run, unless it is the run's own branch.

Every forge call runs off the scheduler loop and posts its answer back; a project has one pass in flight. A branch list
or PR list that cannot be read, or may be cut off, deletes nothing, and the next pass reads again. A deletion is one
`wip_branch_deleted` event; a branch already gone is nothing; a failed delete is logged with `task_id`, is one
`resource_kept` event per distinct error and is tried again with a growing pause (SW-27). A pass deletes at most `ReapPerPass` branches per project,
those that never failed first. The calls go to the forge and origin from the control host, for a remote-host project
through its mirror; nothing runs on the worker host.

## `fanin sweep`

`fanin --config DIR sweep` lists the open resources with a `last_error` (`sweep.Stuck`): project, kind, locator, task
and the error, per project in config order (SW-14). It reads the store read-only and deletes nothing; an unreadable
store is an error, never an empty list. `fanin sweep --now` calls `POST /api/v1/reap`: the scheduler sets its
reconcile time to now and runs one reaper pass at its next loop step (`sched.ReapTrigger`, SW-16). The pass keeps
its `ReapPerPass` budget and tries the removals that wait for their pause too (SW-28).

## The backlog list

`fanin worktrees [PROJECT...]` needs `--config`. For each project it reads `git worktree list --porcelain`, skips the
project checkout and prints project, path, branch, task state (the task whose run names that worktree, else
`orphan`) and whether `HEAD` is an ancestor of the local `refs/remotes/origin/<branch>` (`yes`, `no`, `unknown`).
It runs git locally, fetches nothing (so `pushed` is as fresh as the last fetch) and deletes nothing. A worktree
created before the `resources` table existed has no row, so the reaper never removes it: the backlog is the owner's
to clear.
