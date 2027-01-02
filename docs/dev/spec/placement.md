# Host placement

Status: built. A new task starts on an [allowed host](#the-allowed-hosts), the one with the fewest live workers for its
size ([the choice](#the-choice)); the scheduler asks [the seam](#the-seam) before the model pick and again before the
run is written. A task then keeps its host ([kept host](kept-host.md),
[concept](../concepts/load-placement.md)). Nothing reads a host's CPU, memory or load: the health probe's answer of
the host's own `fanin host-probe` names its OS, architecture and cores, and the cores only normalize the worker count.
Scenarios: [`LD`](../scenarios/LD-load-placement.md).

## Hosts of a project

`hosts` lists the hosts a project may use ([config](config.md#project-settings)); `host: a` means `[a]`. The first is
the home: what `fanind` reads for itself (review worktrees, the wip heads, the project info) stays there, and a list
of one host starts every task there. Among several each new task gets [its own](#the-choice).
`path` and `worktree_dir` are the same on every host unless `host_paths` says otherwise.

`host_paths.<host>` gives a listed host its own `path` or `worktree_dir`; a key or entry left out is the project's.
`config.Project.OnHost` is the one place that resolves it, and `sched` binds a task's project with it (`onHost`). A
loaded project carries the control host's values (the entry of `local`, else the file's own), so a reader that is not
about a task needs no binding. `Project.Own` keeps the file's values for the next binding.

Every listed host is wired at the start: its runner, tunnel, probe and run-file host, the sweep of its run temp
directories and its host gate. A listed host without a runner fails the start, naming the project and the host.
`max_parallel` stays the project's limit over all its hosts; the capacity of a host counts it for every project
that lists the host, as each host may get all of them.

## Labels

A host has labels, like the `runs-on` of a CI runner. `os:<goos>` and `arch:<goarch>` are reserved for labels the
probe measures: the health monitor keeps them from the host's first answer on. A need may name one, but it
may not be written as a label (rule `label-name`). Every other label (`[a-z0-9][a-z0-9_.-]*`, at most 63
characters) is the owner's statement: `hosts.<name>.labels` in `hosts.yaml`, `local_labels` in `fanin.yaml` for
`local`.

## Needs

A task's needs are the union of its own needs (none until `task add` takes them), the project's `needs` and the
needs of every `needs_rules` entry whose label the task carries (`config.Project.TaskNeeds`).

A host is allowed for a task only when it has every needed label, a hard filter that no priority, fix lane or start now
passes ([allowed hosts](#the-allowed-hosts)). A task without needs may start on every host of its project.

Needs that no host of the list can meet are refused, naming the project, the missing label and the fix (rule
`needs-unmet`). At config load one host must state every label of the project's `needs`, alone and together with
each rule's needs. `os:` and `arch:` needs are never judged at load: only the probe's answer can tell, and there is
none at load.

## The probe answer

The health probe runs `fanin host-probe` on the host ([remote hosts](remote-hosts.md#the-platform-in-the-probe-answer));
the answer names the build, the protocol number, the tunnel, and this host's `os`, `arch` and `cores` (from
`runtime.GOOS`, `GOARCH` and `NumCPU` of the host's own binary). `local` has no probe: its platform is the build
`fanind` itself runs in, known from its first step. The cores of a host normalize [the choice](#the-choice); a host
that has never answered has none, and a host without cores is not `os:` or `arch:` allowed either.

The same command measures filesystems when asked: `fanin host-probe --disk <path>` adds a `disks` entry per asked
path, and a path that does not exist yet is measured at its nearest existing parent and keeps its asked name (a new
host has no `worktree_dir` before its first start). The health monitor asks a host for disks only once one of its
answers carried a protocol number `fanind` serves; the first probe, and the one after any failed probe, asks without
the flag, so an older `fanin` on the host never sees a flag it cannot read.

## The host check

`host_check` proves a project's toolchain on a host. `cmd/fanind/hostcheck.go` runs it on every host the project lists
(`sh -c`, 60 s limit, in the host's `workdir`, on `local` in the project's `path`), one loop per host:

- on `local` when `fanind` starts, on a worker host when a probe finds it `up`, also after it was down;
- again at the next look (30 s at the latest) after a reload changed the command;
- again 5 min after a run that did not pass, so a toolchain installed meanwhile is found without a restart.

| Result | When |
|---|---|
| passed | exit 0 |
| failed | any other exit code, a missing program included; the detail is the first output line |
| unknown | not run yet for this command since the host came up, or it cannot be run: ssh failed, a timeout, an unreadable answer |

Only `passed` allows a start. The results are kept in memory; the detail is redacted and cut to 200 characters. A new
result wakes the scheduler. `fanin doctor` runs the same check on its own
([remote hosts](remote-hosts.md#doctor-rh-29)).

## The allowed hosts

A host is left out for a new task, each with its reason in the answer (`internal/sched/place_spread.go`,
`place_fit.go`). The first that applies is named:

| Reason | When |
|---|---|
| `worker_kind` | a worker host and a task whose next run is of the kind `opencode` (its own kind, the project's or its quota fallback), which runs on the control host only |
| `endpoint_host` | the kind of the task's next run (its own, the project's or its quota fallback) has an [`endpoint.host`](config.md#worker-kindsyaml) and this is another host, `local` included (LD-33) |
| `verify_maintain` | a worker host and a `verify-maintain` task of a project with `verify_run`: fanind makes the run's evidence directory on the control host, where the verify run runs (VF-62) |
| `label_missing` | the host lacks a [needed](#needs) label: nobody states it, or another `os` or `arch` was measured; also an `os:` or `arch:` need on a host without an answer yet, which is asked after the health |
| `not_up` | its health is not `up`; a host not probed yet is not up, `local` always is |
| `no_mirror` | a worker host without the project's mirror on the control host, or one that cannot be read; the text names the `git clone --bare` to run. Without the mirror of the home, when that is a worker host, every host is left out, `local` included: `fanind` reads the project through it (forge, review, picker) wherever the task runs |
| `host_check_failed`, `host_check_unknown` | the project has a `host_check` that did not [pass](#the-host-check) there |

- `endpoint.host` holds for every start, the one host of a project and a kept host included: a task kept elsewhere
  waits there. There is no fallback to another host or kind. A pinned host the project does not list is in no
  candidate list, so the task waits with every host's reason. A host that takes no new work (not `up`) is waited for.
  A quota fallback to such a kind is taken only while a host takes it; otherwise the next candidate is tried, and
  without one the task waits for its quota and is judged again within a minute. A fallback whose start no host takes
  is forgotten. A handover off the pinned host starts no run: the task goes to the state a spent run budget would
  give it, with the reason.
- Labels and `host_check` also hold for the one host of a project and for a [kept host](kept-host.md); without `needs`
  and `host_check` such a start is as before. A kept host the project no longer lists still needs the labels; only the
  `host_check` is not run and not asked for there.
- A task with a kept host is answered with that host or with none and never moves; the other hosts carry the reason
  `kept_elsewhere`.
- No host left: the task stays queued, no picker call and no run row are spent, and the task behind it starts in the
  same pass. [The wait](#the-wait) names the reason of each host.
- The project is held (RH-5) only when none of its hosts is up. One host down holds the tasks kept there and nothing
  else.
- A start from another task's commit is refused by `internal/worktree` on a worker host, the chosen one included. The
  scheduler builds no such start, so there is no filter for it.

## The choice

Among the allowed hosts of a new task the live workers decide, counted per core:

- The host with the fewest live workers for its cores takes the task; on a tie the first of the list, so the first
  host stays the home with the warm caches. The cores of every candidate are known from the probe's answer (the
  control host's are its own); when one is unknown the plain count decides. A live worker is a run whose newest run
  of a task has not ended, counted on the host of that run, the task's host or the project's in that order.
- A start that waits for its picker counts on the host chosen for it, so two starts of one pass do not land on the
  same host. The workers of every project count.
- Every host not chosen carries the reason `not_best` with both live counts.
- A count of live workers that cannot be read fails the step; it is never taken as zero.

## The wait

A ready task no host takes has the wait kind `host` when a host that is not `up` is among the reasons, else
`host_full`. Both are planned waits: `fanind` asks the hosts again by itself, so a project whose ready tasks all wait
like this raises no stalled loop. The scheduler publishes the wait with its queue; `fanin why` and the waiting line take
it from there (`internal/sched/place_why.go`). The code of `fanin why` is `timer` for both, as the contract's set of
codes is closed ([api](api.md#waiting-reasons-scenarios-ui-r15)); the sentence and the wait kind tell them apart:

- `task t12 waits: host A lacks docker, host B is unreachable.`
- `task t12 waits: its worktree is on host A, which is unreachable. A started task never moves.`
- `task t12 waits: it needs docker, only host B has it, and host B is unreachable.`

The short reason of the queue row joins the reason of each host, leaving out the chosen one and the hosts a kept task
may not move to. For a started task it names its own host only: the hosts it may not move to are no reason.

## The seam

The scheduler asks for the host of a start through `sched.Placer` (`Deps.Placer`, `internal/sched/place.go`) and
knows no limit or mode itself.

`Place(ctx, task, p)` answers a `Placement`:

| Field | Meaning |
|---|---|
| `Host` | where the run starts; empty when the task may start nowhere now |
| `Candidates` | the hosts looked at, in list order, each with one reason: kind, text, the health of a `not_up` host and the labels a `label_missing` host lacks |

- `task.Host` in the question is the host the task must stay on: its [kept host](kept-host.md), else the host of the
  worktree that has its branch, else empty. An answer that names another host is `sched.ErrPlacedElsewhere`.
- It is asked twice. Before the pick, for every ready task about to start (`fill`, the fix lane's own slots, the fix
  task of a ci hold, start now, the lane of a paused project): a task without a host is skipped, so the next one
  starts in the same pass, and no picker call and no run row is spent. Again right before the run is written: that
  answer binds, and `Started(host, run, at)` books the start in the same step of the loop.
- A handover keeps its host and is not asked; its fresh run is booked. A plan task starts no run and is not asked.
- An error without a host fails the step, naming the task and the project. An error beside a host is logged with
  `task_id` and `project`, and the start proceeds.

Without a `Placer`, as `fanind` runs it, the scheduler uses its own spread: [the allowed hosts](#the-allowed-hosts)
and [the choice](#the-choice). For a project with one host the answer is the kept host, else the project's, whatever
its health beyond the filters above. `Started` books nothing there: the worker count is read from the store on every
answer.

The dispatch fills the projects one after another in the order of the config
(`internal/sched/dispatch_fill.go`); what one project's fill starts never depends on another's, because no host limit
is shared between them.

## Not in this spec

- Reading a host's CPU, memory, load average or free disk to judge a start. The health probe keeps `os`, `arch` and
  `cores` and the disk numbers of a host that is asked for them; the disk of a host is a doctor row
  ([remote hosts](remote-hosts.md#doctor-rh-29)), not a gate.
- A `prefers` list on a task (labels a host should have but need not): `needs` is meant as a hard filter.
