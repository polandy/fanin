# Load-aware placement

Status: built are the config side (hosts, labels, needs), the load reading with its transport
([ADR-0034](../adr/0034-own-load-probe.md)), the judge ([the rule](#the-rule)), and [the keeper](#the-keeper), which
records what the rule would do. A new task starts on the [allowed host](#the-allowed-hosts) with the lowest charged load
([the choice](#the-choice)); with `placement.load: enforce` it [waits](#the-hold) while that host is full. A task then keeps its host
([kept host](kept-host.md), [concept](../concepts/load-placement.md)). Scenarios:
[`LD`](../scenarios/LD-load-placement.md).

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
probe measures; [the keeper](#the-keeper) has them from the first reading on, in every mode. A need may name one, but it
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
each rule's needs. `os:` and `arch:` needs are never judged at load: only a reading can tell, and there is none at load.

## The reading

`internal/hostload` reads it. The reader is stateless and prints counters; a rate is the difference of two readings.
A field it cannot read is absent, never zero.

| Field | Unit | Linux | macOS |
|---|---|---|---|
| `os`, `arch` | | `GOOS` and `GOARCH` of the host's binary | the same |
| `cores` | CPUs | `/sys/devices/system/cpu/online` | `hw.logicalcpu` |
| `load1` | | `/proc/loadavg`: runnable tasks and tasks waiting for disk | `vm.loadavg`: runnable threads only |
| `memory_available` | bytes | `MemAvailable` of `/proc/meminfo` | free, inactive, purgeable and speculative pages of `vm_stat` |
| `memory_total` | bytes | `MemTotal` of `/proc/meminfo` | `hw.memsize` |
| `memory_pressure` | `normal`, `warn`, `critical` | absent | `kern.memorystatus_vm_pressure_level` |
| `swap_out` | bytes since boot | `pswpout` of `/proc/vmstat`, times the page size | `Swapouts` of `vm_stat`, times its page size |
| `cpu` | `busy`, `total` ticks since boot | the `cpu` line of `/proc/stat`; idle and iowait are not busy | absent: the host ticks need a Mach call, so cgo |
| `disks` | per asked path: `path`, `free`, `total` in bytes | `statfs`, free for an unprivileged process | the same |

- A disk path that does not exist yet is measured at its nearest existing parent and keeps its asked name: a new host
  has no `worktree_dir` before its first start. A path that cannot be measured has no entry.
- `hostload.Decode` is strict: an unknown field, a negative or non-numeric counter, a missing `os` or `arch` or a
  second value make the whole reading absent.

## Transport

`fanin host-probe` prints the reading as `load` ([remote hosts](remote-hosts.md#the-load-in-the-probe-answer)).
The health monitor gives each probe's answer to [the keeper](#the-keeper). `local` has no probe: `fanind` runs the
same reader in process on the same 30 s tick, for the disks of the projects on `local` (it has no `workdir`).

## The rule

`internal/hostload` judges a host from what the caller passes in (`hostload.Load`): its last readings, the live workers
of all projects on it, `max_workers`, the disk paths and its recent starts. It does no I/O and has no clock and no
store. A host is `room`, `full` or `unknown`. All numbers are constants of the package; there is no config key for them.

| Measure | Full | Room again | Kind | Why |
|---|---|---|---|---|
| `workers`: live workers, the runs that hold a slot | at `max_workers` | below it | hard | exact and without delay; the caller passes the sum of `max_parallel` of the host's projects when no `max_workers` is set |
| `disk`: free space of `workdir` and each `worktree_dir` | below 10 GiB or 5 % | above 15 GiB and 8 % | hard | a full disk breaks every running worker, not only the new one |
| `memory`: available memory after the charge | below 4 GiB or 10 %; macOS also at pressure `warn` | above 6 GiB and 15 %, pressure `normal` | soft; hard below 5 % or at pressure `critical` | a worker with its builds and tests needs a few GiB; below that the kernel kills something |
| `load`: `load1 / cores` after the charge | at 1.0 in four readings in a row (90 s) | at 0.7 in two readings in a row | soft | at 1.0 every core has work waiting; more workers only make each one slower. One test run fills every core for minutes, and the Linux load counts tasks that wait for disk too, so one reading says little about the host |
| `swap`: swap-out rate | over 1 MiB/s in two readings in a row | none in two readings in a row | soft | used swap is harmless; swap being written means memory is short now |

CPU busy and pressure stall are shown only, never judged: CPU busy stops at 100 % and cannot tell 1x from 3x overload,
and pressure stall is not available everywhere.

### The verdict

`Load.Judge` gives the state of the host, `Load.Admit` the answer for one start. Each verdict carries the measure, the
value, the limit, the unit and whether the limit is hard or soft; a disk verdict also names its path.

- When several measures hold, a hard limit decides before an unknown, and an unknown before a soft limit. Within one
  kind the order is workers, disk, memory, load, swap.
- The limit is the upper one while the value is over it. A host that is still full below it shows the lower limit, the
  one it must get under.
- `room` shows the charged load per core against 1.0, the number that hosts are compared by.
- A pressure is the number 0 (`normal`), 1 (`warn`) or 2 (`critical`).

### Hysteresis

- One reading over the upper limit makes a measure full at once: disk, memory (soft and hard) and macOS pressure. The
  load needs four readings in a row at or over 1.0 (`hostload.LoadFullAfter`, about 90 s), the swap rate two. A measure
  has room again only after two readings in a row (60 s) under the lower limit. A value between the limits changes
  nothing, so a host whose first reading is there has room.
- The charge of the starts is not held back by this: `Load.Admit` still refuses a start whose charge brings the newest
  reading to 1.0 per core, on a host whose state is `room`, and the choice among hosts compares the charged load of the
  newest reading. Only the host's state waits for the lasting load. Such a hold names the charged load of the newest
  reading (with this start), without a time; the host's state, and so the 30-minute note and the held tasks of the Hosts view, stay with `room`.
- The state is kept per host and measure in a value (`hostload.State`) that `Load.Observe` returns and the caller
  stores. It is not persisted: after a restart every host is `unknown` until its first reading.
- "In a row" ends at a reading without the field and at a gap of more than 90 s. A reading not newer than the last one is
  ignored. Neither a gap nor a missing field clears a full measure.
- A full load verdict carries how long the load has been at or over 1.0: from the first reading of the row to the newest
  one (`Verdict.For`), in the one time format of the views (whole minutes rounded to the nearest, at least 1 min, two
  units at most, days from 48 h, [design concept](../design-concept.md)): `Full: load 1.3 per core for 2 min, limit
  1.0`; four readings, 90 s, are 2 min. A host still full between the limits shows no time. The `host_load` event's
  `value` is the newest reading; its detail names the time as well.
- The swap-out rate is the growth of the counter over the time since it was last read. The first counter gives no rate
  and holds nothing.

### Unknown

A host is `unknown`, with a reason, when

- it has given no reading yet, or the last one is older than 3 probes (90 s);
- the last reading lacks a judged field: `cores` (or it is 0), `load1`, `memory_available`, `memory_total` (or it is 0),
  `swap_out`, one of the judged disk paths, and on macOS `memory_pressure`;
- the `swap_out` counter went backwards, as after a reboot: there is no rate, never a negative one. The next reading
  has one again.

`unknown` is never `room`. It holds ordinary starts, and a priority start passes it like a soft limit, but not a hard
limit that can still be judged: the live workers always, disk and memory when a reading that is not stale has them. A
measure the last reading lacks is not judged by an older value. A measure with several inputs (the disk paths; memory
and the macOS pressure) is judged by those that are there: when one of them is over a hard limit, or a full disk is not
yet over its room limits, the measure is full, not `unknown`, although another input is missing.

All this is about the load reading: a host that is not `up` takes no start of any class
([remote hosts](remote-hosts.md)).

### Settling

A start is unsettled for 3 min, three time constants of the 1-minute load, which then shows 95 % of the worker. Each
unsettled start is charged 2 cores and 4 GiB on top of the reading. A reading is judged with the charge of the starts
unsettled at that time. A new start is allowed only while the charge that includes it stays inside the upper limits:
`(load1 + 2 x (unsettled + 1)) / cores < 1.0`, and the memory left is not below 4 GiB or 10 %.

An idle 16-core host with enough memory takes 7 starts in one pass and then waits. An idle 2-core host, or one with less
than 8 GiB available, never takes an ordinary start, only priority ones. That is intended.

A held start can meet a host whose own state is `room`: only the charge of that start is too much. The host's state then
does not change.

### Classes

| Class | Starts | Hard limit | Soft limit or unknown |
|---|---|---|---|
| `ordinary` | all others | holds | holds |
| `priority` | the fix lane, `high` (not on a `learn` task, LR-30), a handover's fresh run | holds | passes, one per host in 3 min |
| `start_now` | the owner's start now | passes `max_workers` (CH-63), held by the others | passes, shares the one pass |

Only a start that went past a soft limit or an unknown uses up the pass; a priority start on a host with room does not.
After a restart it is not known whether a young priority run was a pass: the caller counts it as one.

### Order of the waiters

When several projects wait for one host's free slot, `hostload.Offers` gives the order:

1. Each project offers exactly one task: its fix-lane task, else the one its own pick order puts first.
2. The fix lane goes first, then projects with rank `top`, then rank `normal`.
3. Within each of these the offered task that has waited longest goes first, then the project name decides.

Rank is the project key `rank`, default `normal` ([config](config.md)). The scheduler serves the projects in this order
while the load can hold a start, that is with `enforce` ([the hold](#the-hold)); with `off` and `observe` the key changes
no start.

Rank reserves nothing: when no top project has an offer, a normal project gets the slot. A `low` task of a top project
starts before a `high` task of a normal one.

### Choice among hosts

`hostload.Choose` picks among the hosts an ordinary start may go to: the lowest charged load per core; among the hosts
within 0.1 of that lowest the fewest live workers; then the order of the list given.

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
| `label_missing` | the host lacks a [needed](#needs) label: nobody states it, or another `os` or `arch` was measured; also an `os:` or `arch:` need on a host without a reading yet, which is asked after the health |
| `not_up` | its health is not `up`; a host not probed yet is not up, `local` always is |
| `no_mirror` | a worker host without the project's mirror on the control host, or one that cannot be read; the text names the `git clone --bare` to run. Without the mirror of the home, when that is a worker host, every host is left out, `local` included: `fanind` reads the project through it (forge, review, picker) wherever the task runs |
| `host_check_failed`, `host_check_unknown` | the project has a `host_check` that did not [pass](#the-host-check) there |

- `endpoint.host` holds for every start, the one host of a project and a kept host included: a task kept elsewhere
  waits there. There is no fallback to another host or kind. A pinned host the project does not list is in no
  candidate list, so the task waits with every host's reason. A host that takes no new work (not `up`, or held by the
  load) is waited for. A quota fallback to such a kind is taken only while a host takes it; otherwise the next
  candidate is tried, and without one the task waits for its quota and is judged again within a minute. A fallback
  whose start no host takes is forgotten. A handover off the pinned host starts no run: the task goes to the state a
  spent run budget would give it, with the reason.
- Labels and `host_check` also hold for the one host of a project and for a [kept host](kept-host.md); without `needs`
  and `host_check` such a start is as before. A kept host the project no longer lists still needs the labels; only the
  `host_check` is not run and not asked for there.
- The filters are the same with `placement.load` `off`, `observe` and `enforce`.
- A task with a kept host is answered with that host or with none and never moves; the other hosts carry the reason
  `kept_elsewhere`.
- No host left: the task stays queued, no picker call and no run row are spent, and the task behind it starts in the
  same pass. [The wait](#the-wait) names the reason of each host.
- The project is held (RH-5) only when none of its hosts is up. One host down holds the tasks kept there and nothing
  else.
- A start from another task's commit is refused by `internal/worktree` on a worker host, the chosen one included. The
  scheduler builds no such start, so there is no filter for it.

## Sessions of an endpoint

`endpoint.max_sessions` (at least 1, unset is 1) caps the runs that live on one endpoint at a time, over all projects
(LD-34 to LD-38, `internal/sched/endpoint_sessions.go`): the memory for session caches limits a local server, and a
host's `max_workers` counts runs of every kind.

- **One endpoint** is one server: kinds whose `base_url` differ only in case, a default port or a trailing slash share
  the count, and so do the loopback names of one `endpoint.host`. Each kind starts a run only while that count is below
  its own `max_sessions`.
- **A run** holds its session from the write of its run row until the row ends, also while its task gates or waits for
  the owner: its Claude session stays open. `runs.worker_kind` keeps the kind it started with, so a restart, a changed
  project kind or a quota fallback does not change the count, which is read from the rows. A row stored before that
  column counts by its task's kind, else its project's.
- **Headless runs** count too: a pick and a triage on the endpoint of `picker.kind`, a planner run on that of its worker
  kind. A pick and the run it is for hold one session together when both use the same server. Reviews and verify runs have
  no worker kind and never run on an endpoint, so there is nothing of them to count.
- **Full:** the task stays queued with the reason `endpoint_full` and [the wait](#the-wait) `host_full`, and the task behind
  it starts in the same pass. No pick is spent on a task whose run or picker would not fit. Start now, the fix lane and
  `high` wait as well. A plan task waits only for a planner run, not once its plan is approved or dropped. A quota
  fallback to a full endpoint is not taken, and `backlog_pull` pulls no fix that would wait for one.
- **A triage never waits**, as its own task may hold the last session: on a full endpoint it counts as failed.
- **A handover** takes over the session of the run it replaces. When the kind changed to one whose endpoint is full, the
  handover waits and the spent run stays live until a session is free.
- A count that cannot be read fails the step: nothing starts. For a kind without an endpoint nothing is counted.

## The choice

Among the allowed hosts of a new task:

- With `observe` or `enforce` the keeper chooses (`hostLoads.Choose`): among the hosts with room the lowest charged
  load per core, within 0.1 of it the fewest live workers, then the order of the list. When none has room, the same
  order among the hosts that admit the start by its [class](#classes) (a fix-lane, `high` or start now task passes a
  soft-full host), by charged load per core, one without a reading only when no admitting host has one; then among all
  hosts with a reading. A start that waits for its picker is charged with the pass its class would use, as in
  [the hold](#the-hold); with `observe` the start proceeds and is recorded as
  `would_hold`, with `enforce` the chosen host [holds](#the-hold) it. A host without a reading is chosen only when no
  host has one.
- With `off`, or when no host has a reading, the live workers decide: workers divided by the host's cores when the
  cores of every candidate are known (the probe's reading, the control host's own count), else the plain count; on a
  tie the order of the list.
- A start that waits for its picker counts on the host chosen for it, as a live worker and as an unsettled start, so
  two starts of one pass do not land on the same host. The workers of every project count.
- Every host not chosen carries a reason: `full` or `unknown` with the judge's verdict, else `not_best` with both loads
  or both counts.
- A count of live workers that cannot be read fails the step; it is never taken as zero.

## The wait

A ready task no host takes has the wait kind `host` when a host that is not `up` is among the reasons, else
`host_full`. Both are planned waits: `fanind` asks the hosts again by itself, so a project whose ready tasks all wait
like this raises no stalled loop. The scheduler publishes the wait with its queue; `fanin why` and the waiting line take
it from there (`internal/sched/place_why.go`). The code of `fanin why` is `timer` for both, a wait on the load included, as the contract's set of codes is
closed ([api](api.md#waiting-reasons-scenarios-ui-r15)); the sentence and the wait kind tell them apart:

- `task t12 waits: host A lacks docker, host B is unreachable.`
- `task t12 waits: its worktree is on host A, which is unreachable. A started task never moves.`
- `task t12 waits: it needs docker, only host B has it, and host B is unreachable.`
- `task t12 waits: the endpoint of kind local has no free session (2 in use, limit 2). It starts when one of them ends.`

The short reason of the queue row joins the reason of each host. For a started task it names its own host only: the
hosts it may not move to are no reason.

A host that is full is named with its measure, value and limit (`host A is full (load 1.4 per core, limit 1.0)`). With
`observe` this shows only in the reasons of the hosts not chosen; with `enforce` it is [the hold](#the-hold) of a task.
When the task waits for one host only and that host is full, a second sentence says what starts it:
`It starts when host A has room.`, or for a task of a normal project that tasks of top-ranked projects are held before
it, `2 tasks of top-ranked projects start before it.` A host without a usable reading is named by it:
`host A has given no load reading for 2 min` (whole minutes from one minute on, else seconds), or the field the reading
lacks with the age of the reading.

## The hold

With `placement.load: enforce` an answer whose host the judge does not admit names no host
([the seam](#the-seam)). The two kinds of an answer without a host share one skip: no allowed host (labels,
`host_check`, not `up`, the kept host) in every mode, and an allowed host that is full or without a reading in `enforce`
only. In both the task stays queued, no picker call, run row or stuck budget is spent, the task behind it starts in the
same pass, and the wait is [planned](#the-wait): `host_full`, or `host` while a host that is not `up` is a cause. A
project whose ready tasks all wait like this raises no stalled-loop question (WD-13).

- **Classes.** The fix lane, a `high` task and start now are asked with their [class](#classes): they pass a soft-full
  or `unknown` host, one per host and settling time, and never a hard limit; start now passes `max_workers` too
  (CH-63). A handover's fresh run is not asked: it replaces a worker on its host and is booked, taking the pass when it
  needs one. A nudge to a live worker starts nothing and is never held.
- **The pick is charged.** A start whose picker runs counts on its host like a booked start, with the pass its class
  would use, from the answer before its pick until its run is written (`Deps.Loads.Watch` gets the classes of the other
  starts in their pick on that host). So the host's last room goes to one pick.
- **Order.** While the load can hold (`LoadWatch.Holds`), dispatch gives one start at a time to the project whose offer
  comes first by [the order of the waiters](#order-of-the-waiters) (`internal/sched/dispatch_offer.go`). Each project
  offers, of the ready tasks its fill could start now (not backing off, admitted by the PR limits, its fix lane free, no
  hold keeping it back, a host to start on), the fix-lane one, else the first of its own pick order, and its fill tries that task first; the rest of
  its pick order is unchanged. A project that starts nothing in its turn is not asked again in that pass, so a normal
  project takes the slot no top-ranked task can use (none ready, `max_parallel`, an active PR, a quota wait). The
  project of an offer that cannot be read is held as a failed step.
- **Errors.** A keeper that cannot answer fails the step without a host: no start, the error is logged, and the project is
  tried again after its retry time.
- **The note.** When a host has been without room for 30 min (`FullNoteAfter`) while it holds at least one task (a task
  held within the settling time), the owner gets one note naming the host, the measure and the waiting tasks; load from
  outside fanin does not clear by waiting. It says `has been full`, or for a host without a usable reading `has had no
  usable load reading`. A note that cannot be sent is tried again on the keeper's next tick; one that
  was sent is not sent again until the host had room in between. Its notify key is `host_full:<host>` with the time the
  host became full as its state. `observe` sends no note.

## The seam

The scheduler asks for the host of a start through `sched.Placer` (`Deps.Placer`, `internal/sched/place.go`) and
knows no reading, limit or mode itself.

`Place(task, project, class)` answers a `Placement`:

| Field | Meaning |
|---|---|
| `Host` | where the run starts; empty when the task may start nowhere now |
| `Candidates` | the hosts looked at, in list order, each with one reason: kind, text and, for `full` and `unknown`, the judge's verdict |
| `WouldHold` | the start proceeds only because no hold is in force: the host is full or unknown |

- `task.Host` in the question is the host the task must stay on: its [kept host](kept-host.md), else the host of the
  worktree that has its branch, else empty. An answer that names another host is `sched.ErrPlacedElsewhere`.
- The class is `start_now` for the owner's start now, `priority` for the fix lane and `high`, else `ordinary`.
- It is asked twice. Before the pick, for every ready task about to start (`fill`, the fix lane's own slots, the fix
  task of a ci hold, start now, the lane of a paused project): a task without a host is skipped, so the next one
  starts in the same pass, and no picker call and no run row is spent. Again right before the run is written: that
  answer binds, and `Started(host, run, at)` books the start in the same step of the loop, so two projects that picked
  at once cannot both take the last room.
- A handover keeps its host and is not asked; its fresh run is booked. A plan task starts no run and is not asked; its
  planner run only needs a free [session](#sessions-of-an-endpoint) of an endpoint kind.
- An error without a host fails the step, naming the task and the project. An error beside a host is logged with
  `task_id` and `project`, and the start proceeds.

Without a `Placer`, as `fanind` runs it, the scheduler uses its own: [the allowed hosts](#the-allowed-hosts) and
[the choice](#the-choice). For a project with one host the answer is the kept host, else the project's, whatever its load.

`Deps.Loads` (`sched.LoadWatch`) sees each answer that names a host, whichever `Placer` gave it, with the classes of
the other starts on that host that wait for their picker; it sets `WouldHold` and the reason of that host, or with
`Holds` (`enforce`) takes the host out of the answer, and is told of each start. It also makes [the choice](#the-choice). `fanind` wires the keeper there. The log line of
a start on one of several hosts names why the others were not chosen, never the load of the chosen one.

## The keeper

`cmd/fanind/hostload.go` (its loop: `hostload_loop.go`) holds, in memory only and per host, the judge's hysteresis
state, the newest reading, `os` and `arch`, the live workers and the unsettled starts. It keeps them in every mode of `placement.load`.

- Live workers are counted from the store by the host of the run; a run without one counts on its project's host. A
  live run counts only when it holds a slot (`model.HoldsSlot`): one whose task is gating, paused, waits for the owner or
  is after its merge does not. A live run whose task cannot be read counts, on its own host or `local`. The unsettled
  starts and the priority pass still count every start, also one whose run has stopped working since.
  `max_workers` is read from the current config, so a reload is in force at once.
- A host that answers without a usable load (an older `fanin`, a protocol `fanind` does not serve) is `unknown` with
  the reason `no load reading`. A host that does not answer keeps its last reading until that is stale (90 s).
- After a restart every host is `unknown` until its first reading. The runs younger than 3 min are charged again; one
  of a fix-lane or `high` task counts as a used pass. A store that cannot be read then stops the start of `fanind`.
- When the live workers cannot be counted after a reading, the error is logged, the reading still counts and no
  change of state is recorded until the next reading.
- A handover's fresh run is charged to its host and uses the pass when it needs one; it is never a would-hold.
- In `enforce` a start it does not admit names no host, records the task as held on the host (with its project) and
  writes no would-hold. The reason of a held task of a normal project outside the fix lane counts the tasks of
  top-ranked projects the host holds (`PlaceReason.Ahead`). It keeps the time each host was last seen without room for
  [the note](#the-hold), which its loop sends (`cmd/fanind/hostload_note.go`).

## The modes

`placement.load` in `fanin.yaml`, live:

| Value | Effect |
|---|---|
| `off` (default) | a start reads no load, the live workers choose the host, and no `host_load` event is written; the readings, `os` and `arch` are still kept and exported as metrics |
| `observe` | the load chooses the host; every start proceeds; what the rule would do is recorded |
| `enforce` | as `observe`, and a start the judge does not admit [waits](#the-hold); the waiting projects take a host's slots in [order](#order-of-the-waiters). No mode warns at `config validate` |

In `observe`:

- Each change of a host's state appends one `host_load` event with the state before and after, the measure, the value
  and the limit, or the reason in its detail when nothing was measured. A host that no `loop: fanin` project may use
  gets none. An event that cannot be written is tried again after the next reading, with the state of that reading.
- A start that the judge would hold gets one `host_load` event with the detail `would_hold`, the project, the task and
  the run, and raises `fanin_host_would_hold_total`. Only the binding answer counts, never the one before the pick. A
  start that uses the priority pass is no would-hold. The event is written beside the start, not in its step; when that
  fails it is tried again on the next tick, and lost only with a restart.
- When the store cannot be read for the live workers the error is logged with `task_id` and `project`, and the start
  proceeds without a judgement. In `enforce` the answer names no host instead, so the step fails closed.

## The idle watch

On each tick of its loop, in every mode of `placement.load` (also `off`), the keeper joins the free places of each
host with the waiting work that may run there (LD-22 to LD-29). It starts nothing, asks nothing and changes no wait.
The rule is pure (`internal/hostload/idle.go`); the keeper (`cmd/fanind/hostload_idle.go`) reads the scheduler's
published queues, the live runs and the host health, and keeps the state in memory only.

- **Free places** of a host: `max_workers` (for this host `local_max_workers`, else the sum of `max_parallel`) less the
  runs on it that hold a slot (`model.HoldsSlot`: a run whose task gates, merges, is parked or waits for the owner holds
  none). A run stored without a host counts on the control host (`local`), never on its project's host. A host that is
  not up has none; while `placement.load` is not `off`, neither has one whose load is `full` or `unknown`. With `off`
  the load is not read. The load judge's worker measure counts the same runs ([The keeper](#the-keeper)), so runs that
  gate or wait never make a host `full`.
- **Waiting work** of a host: the `queued` tasks (never `backlog`) of the `loop: fanin` projects that list the host,
  that the host is allowed for by `sched.Deps.Unfit`: the task's kept host (one kept elsewhere is not this host's work),
  its configured worker kind (an `opencode` worker runs on the control host only), its labels and the host_check. A
  task that continues a branch whose open worktree is on a host of its project is kept on that host, as for a start
  (LD-14); the worktree's host is read from the store. The scheduler's short-lived quota fallback of a worker kind is
  not read.
- **Idle with work waiting**: free places and waiting work in every tick for `hostload.IdleAfter` (15 min). One tick
  without either ends the stretch; a restart starts the count again. While a drain or a deploy drain holds every start,
  no host is idle: the drain is the cause and `fanin status` shows it already, so a stretch ends and none begins. A
  host that no `loop: fanin` project lists any more after a reload ends its stretch on the next tick; once its `busy`
  event is written (or none is owed) the watch forgets it, so it leaves the snapshot and the metric.
- **The cause**: each project's first waiting task, in the scheduler's pick order, names a key: the kind and the root
  task of its published wait (`model.Waiting`), or the kind and no root. A task without a published wait has the kind
  `ready`. Each key counts every waiting task of the host whose wait has it; the most tasks win, on a tie the key whose
  first task has waited longest (its `created_at`), then the lower task ID. `ready` winning means the scheduler does not
  start a task nothing holds: the keeper logs it at WARN with the `task_id` once, when the event naming it is written.
- **The sentence** (`hostload.IdleSentence`): `Host <name>: <free> of <max> places free for <minutes> min while <n>
  tasks wait.`, then the cause in the words of the wait (`model.Waiting.RootClause`):
  - a root of the same project: `<m> stand behind <root>, which <what the root does>.` (`which is running`, `which is
    in the gate`, as `fanin why` says it);
  - a root of another project: `<m> stand behind <root> in <project>: <its state>.`;
  - a root whose wait has no such part (a wait for a start, a circle): `<m> stand behind <root>: <wait text>.`;
  - no root: `<m> of them wait: <short text>.` (`project paused`, `held`); for `ready`: `nothing holds them, yet none
    starts`.
- **The event** `host_idle` (a daemon event, no project) with the attrs `host`, `host_idle_state` (`idle` or `busy`),
  `free`, `waiting`, `kind`, `task` (the root, absent without one) and `since` (RFC 3339, when the stretch began). It is
  appended when the 15 minutes are reached, when the winning key changes and when the stretch ends; never on a tick that
  changes nothing. The idle event's detail is the sentence. The `busy` event carries the numbers of its tick, the kind
  and task last recorded, and the `since` of the stretch it ends; for a host that left the watch the numbers are `0/0`.
  An event that cannot be written is called for again on the next tick, with the state of that tick: a new stretch that
  reaches 15 minutes while the `busy` of the last one is still unwritten gets its own `idle` event with its own `since`.
- **Shown** in the snapshot as `hosts[].idle` ([api](api.md#host-idle)), in `fanin status` (one line per idle host, under
  the host lines) and as `fanin_host_idle_places{host}` ([observability](observability.md#metrics)).
- **Fail closed**: when the published queues, the live runs, the drains or a worktree's host cannot be read, or a
  project that lists the host has no published queue yet, the tick moves nothing for that host, logs the error with
  the host, and the state of the last good tick stays. A host never becomes idle or busy on an unreadable answer.

## Not in this concept

- A `prefers` list on a task (labels a host should have but need not): `needs` is meant as a hard filter.
