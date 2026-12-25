# Kept host spec: the host of a task

Status: the kept host is built; a new task's host is [chosen](placement.md#the-choice) among the allowed ones. The concept is
[load-placement](../concepts/load-placement.md), the scenarios are [`LD`](../scenarios/LD-load-placement.md).

The host a task runs on is a property of the task, `tasks.host`, not of its project. "The project's host" below is its
home, the first host of its list ([placement](placement.md#hosts-of-a-project)): every task without a kept host starts
there when the list has one host, and on the [chosen](placement.md#the-choice) one when it has several.

## The kept host

- `tasks.host` is the host's name, `local` included; empty means only "not chosen yet". `runs.host` says where one run
  ran, from the run's creation on, and is empty for a local run. It outlives `tasks.host`, so the reaper finds the run's
  directory and terminal with it.
- The transaction that creates a run writes it (`Tx.PlaceTask`) when it is empty. Every later run keeps it: a
  handover, a fix round, a resume. A changed `host` of the project moves only tasks without a kept host.
- **A running task never moves.** While an open `worktree` row of the task exists, a write of another host fails with
  `store.ErrHostKept`.
- A task that continues a branch takes the host of the open worktree that has the branch (`Store.BranchHost`), if the
  project still lists that host. Else it is free like any new task.
- The host is released, set to empty, in the transaction that releases the task's last open `worktree` and
  `local_branch` row. The reaper removes the local branch after the worktree, on the same host, so releasing at
  the worktree alone would send that removal to another host. A failed removal keeps both the row and the host.
- Nothing else releases it: a task without such a row (no branch of its own, or filled by the migration after its
  worktree was gone) keeps its host for good.
- Migration 0121 fills the column of a live task, and of one with a worktree left, from its newest run. That run's
  `runs.host` is empty when it ran on the control host and also when it never launched, so 0121 left such a task
  without a host. Migration 0123 fills it while an open `worktree` or `local_branch` row of the task exists, from the
  newest run that launched, the one with a `pane` (`Tx.SetRunWorker` writes pane and host once the start succeeded):
  that run's host, and `local` where it has none. In a project with several hosts the next run, and a task that
  continues the branch, stay with the work that is there. A task without a launched run, or whose rows are all
  released, stays free and the project's host applies.

## Who reads it

`sched.OnTaskHost(p, task)` is the one answer: the project value with `Host` set to the kept host, else the project's.
A step takes it once at its start, before it builds anything. It covers worktrees, run files, verify, the guard and
its stop check, `fanin_push`, the mirror feed, the reaper, the host gate, handover and nudge holds.

Three groups read the project's own host:

- What `fanind` reads for itself (`forges.home`): `forges.control`, `originDir` and what uses them, that is reviews and
  their worktrees, the verify run and its worktree (VF-61), picker, plan and triage checkouts, the pre-go check, scope and clash reads and the wip branches. They
  stay in the mirror of the project's host, so a review worktree is removed from the repository it was made in.
- What is about the project: config validation, doctor, tunnels at start, capacity.
- What is about a run that exists: it reads `runs.host`, its run directory and terminal included.

## A path names no host

The clone and the worktree dir may have the same path on every host of a project (`host_paths`,
[placement](placement.md#hosts-of-a-project), only may differ), so a path alone never decides where git,
the skills or `verify_run.maintain.setup` run (`hostAt`, `cmd/fanind/remotehosts.go`):

- In a worktree the host is that of the task that owns it: the open `worktree` row whose locator is the directory or
  holds it (`Store.TreeOwner`).
- In the clone the caller names the host (`sched.RunnerOn`), also for the owner path list a companion widening reads
  (`GitBranchWork.BaseFile`).
- A path of a project with a worker host in its list, also one whose home is `local`, that no task owns and for which
  no host is named is `sched.ErrTreeHost`. It never runs locally on a guess.
- Every other path is on the control host.

The sweep of the local worktree dir (SW-18) looks only at this host's directories: it leaves one whose task is
kept on another host alone.

## When the kept host cannot take the task

- A host that is not `up` holds the task as RH-31 does, with the same reason and wait. The task does not start
  elsewhere.
- A kept host that is no longer in `hosts.yaml` holds the task with `host <H> is not configured`. Add the host again,
  list it in a project and restart `fanind`, or cancel the task and queue it again without its branch. Removing the
  worktree by hand releases nothing: only the reaper releases the rows, and it needs a runner for that host. The user
  side is in [configuration](../../user/configuration.md#the-host-a-task-keeps).
- Runners, tunnels and probes are wired at start for the hosts a project names. A kept host that no project names any
  more is unreachable for its tasks until a project names it again and `fanind` restarts.
