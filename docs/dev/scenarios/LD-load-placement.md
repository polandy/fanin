## Load-aware placement

The host a task keeps ([`spec/kept-host.md`](../spec/kept-host.md)), hosts, labels and needs
([`spec/placement.md`](../spec/placement.md)) and the doctor rows of a listed host
([`spec/remote-hosts.md`](../spec/remote-hosts.md#doctor-rh-29)). How a start chooses a host is not built.

**LD-14**
- Given: a task whose first run started on host B, and later a project whose configured host is A, also after a restart.
- Then: the first run stored B on the task and the run, and every later run (handover, resume) uses B. While B is
  down the task waits; a B that is no longer configured holds it with `host B is not configured`. No run starts on A.
  A task that continues a branch with an open worktree on B starts on B. Once the reaper has removed the worktree and its
  branch the host is released and the next run may start on A; a failed removal keeps it.
- Two tasks of one project on A and B with the same `path` and `worktree_dir`: git, guard, stop check, push, skills and
  removal of each reach only its own host. The stop check of a remote task compares with `origin/<branch>` and names
  `fanin_push`, that of a local one compares with the upstream and names `git push`. A path of a project that lists a
  worker host, also with `local` first, whose host cannot be told is an error, never a local run.
- The owner path list a companion widening reads (SC-38) comes from the clone on the task's host.
- What `fanind` reads for itself stays on the project's host, wherever the task runs.
- Migrating a store with running tasks fills the host from the newest run; an empty one leaves the project's host.
- Source: concept load-placement. Test: `internal/store/task_host_test.go`, `internal/sched/task_host_test.go`,
  `internal/sched` `TestScopeCompanionReadsSC38`, `internal/verify` `TestVerifyRunsOnTheTasksHost`,
  `internal/guard` `TestStopAsksTheTasksHost`, `cmd/fanind/task_host_test.go`. Mark: CHANGES (new).

**LD-15**
- Given: a project with `hosts: [a, b]`; host a states `docker`, host b `gpu`.
- Then: default needs or a rule that no one host of the list can meet fail the config load, naming the project, the
  label and the fix; an `os:` or `arch:` need does not. `labels: [os:linux]`, an upper-case or spaced label, a
  `needs_rules` entry without needs, `host` beside `hosts`, an unknown host, an empty or repeated list and two hosts
  with one `mirror_dir` fail the load. A valid file loads, `TaskNeeds` returns the union, and `host: a` loads as
  `hosts: [a]`.
- Source: —. Test: `internal/config` `TestLD15HostsList`, `TestLD15Needs`, `TestLD15ReloadClasses`. Mark: CHANGES (new).

**LD-16**
- Given: `host_check` passes on A, fails on B and cannot be read on C.
- Then: `fanin doctor` prints three `host-toolchain` rows with their reasons; an ssh failure or a timeout is a
  failure, never a pass. A stated `docker` whose check fails is a `host-label` warning, not a failure, and the label
  stays.
- Source: —. Test: `internal/doctor` `TestLD16HostToolchain`, `TestLD16HostLabel`. Mark: CHANGES (new).
