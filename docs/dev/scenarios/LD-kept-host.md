## The kept host of a task

The host of a task ([`spec/kept-host.md`](../spec/kept-host.md)). The scenarios of the
[concept](../concepts/load-placement.md) move here with the code that builds them.

**LD-14**
- Given: a task whose first run started on host B, and later a project whose configured host is A, also after a restart.
- Then: the first run stored B on the task and the run, and every later run (handover, resume) uses B. While B is
  down the task waits; a B that is no longer configured holds it with `host B is not configured`. No run starts on A.
  A task that continues a branch with an open worktree on B starts on B. Once the reaper has removed the worktree and its
  branch the host is released and the next run may start on A; a failed removal keeps it.
- Two tasks of one project on A and B with the same `path` and `worktree_dir`: git, guard, stop check, push, skills and
  removal of each reach only its own host. The stop check of a remote task compares with `origin/<branch>` and names
  `fanin_push`, that of a local one compares with the upstream and names `git push`. A path of a project that lists a
  worker host, also with `local` first, whose
  host cannot be told is an error, never a local run.
- What `fanind` reads for itself stays on the project's host, wherever the task runs.
- Migrating a store with running tasks fills the host from the newest run; an empty one leaves the project's host.
- Source: concept load-placement. Test: `internal/store/task_host_test.go`, `internal/sched/task_host_test.go`,
  `internal/verify` `TestVerifyRunsOnTheTasksHost`, `internal/guard` `TestStopAsksTheTasksHost`,
  `cmd/fanind/task_host_test.go`. Mark: CHANGES (new).
