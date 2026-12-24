# Load-aware placement: a task starts on a host that has room

Status: approved by the owner on 2026-12-24 (PR 910), not built. Owner's question: a dashboard shows the load of every
worker host; can fanin use that to decide where a new task starts? Short answer: yes, in two steps, with numbers
fanind reads itself.

It builds on, and does not redo, what is on `origin/main`:

- Remote hosts over ssh ([remote-hosts](../spec/remote-hosts.md), [ADR-0027](../adr/0027-remote-hosts-over-ssh.md)):
  `loop: fanin` projects run their workers on remote hosts, with the host runner, the reverse tunnel, the mirror
  feed and `fanin_push` (owner task fanin-875-rh-enable, done).
- The health probe and its gate (remote-hosts, Health, RH-28 to RH-31; owner task fanin-1608, done):
  `internal/hosthealth` makes one ssh call per host every `ProbeEvery` (30 s), and dispatch starts nothing on a host
  that is not `up` (wait kind `host`, a planned wait).
- Owner task fanin-1113 is named in the request but appears in no doc or PR of the repository; nothing here
  depends on it.

## Today

Checked on `origin/main` (2026-12-24):

- A project has exactly one `host` ([config](../spec/config.md#hostsyaml)), a restart-only key. `local` and remote
  hosts both run workers.
- A host that is not `up` gets no start. A host that is `up` gets every start its projects' slots allow.
- A host's capacity is the sum of `max_parallel` of its projects (`capacityOf`, `cmd/fanind/capacity.go`). It is
  recorded for the stats and shown in the Hosts view; no start reads it.
- Admission counts slots per project ([sched-admission](../spec/sched-admission.md)). Nothing reads CPU, memory,
  load or disk, and two projects on one host know nothing of each other.
- The probe's answer is `{version, protocol, tunnel}`; `local` is not probed.
- Seen in operation: host A at load 49 on 16 cores (3.1 per core) while hosts B and C were nearly idle.

## Decisions

| # | Decision | Recommendation | Alternative, and why not |
|---|---|---|---|
| 1 | Order | Step 1 (hold on an overloaded host), then step 2 (several allowed hosts) | Step 2 alone: it needs step 1's readings and rule anyway |
| 2 | Source of the numbers | fanind's own probe, as a `load` block in the health probe's answer | Prometheus: a second way to fail and a staler number (section 2) |
| 3 | Source down or stale | No ordinary start on that host (fail closed); fix lane and high priority pass up to the hard limits | Start anyway: that is today's behaviour, and it is what overloaded host A |
| 4 | Measures that hold a start | Load per core, available memory, swap-out rate, free disk, live workers | CPU busy and pressure stall are shown, not judged (section 3) |
| 5 | Thresholds | Built-in constants; per host only `max_workers`; `placement.load: off, observe, enforce`; the default is `off`, the first setting to use is `observe` | A threshold key per measure and host: nobody has data to set them yet |
| 6 | Burst of starts | Each start is charged 2 cores and 4 GiB for 3 min | A fixed gap between starts: 5 tasks on an idle 16-core host would take 15 min |
| 7 | Which host of several | The lowest charged load per core; near ties go to the first in the project's list | First in the list with room: host A runs full before B gets anything |
| 8 | Never starve | Fix lane, `high` and start now pass the soft holds, one per host and settling time; an owner note after 30 min full | A forced start after a wait: load from outside fanin does not clear by waiting |
| 9 | Running task | Never moves. The host is fixed at the first run and kept while its worktree exists | Move a parked task: its unpushed work lives only on that host |
| 10 | What a task needs of a host (decided, owner 2026-12-24) | Host labels, like the `runs-on` of a CI runner: `os:` and `arch:` measured, the rest stated in `hosts.yaml`. A task has `needs`; a host is allowed only with every needed label | A host name on the task: the queue should not know host names |
| 11 | Paths on several hosts | The same `path` and `worktree_dir` on every allowed host | A per-host path map: add it when a real setup needs it |
| 12 | ADR | One, with the first code PR: own probe against Prometheus | None: decision 2 is a real tradeoff |
| 13 | Order between projects (decided, owner 2026-12-24) | A project has a `rank` (not the queue rank of a task), `top` or `normal` (default). On a host's free slot: fix lane, then top-ranked projects, then the rest; one rank shares by longest waiting | Priority across projects (the first draft): a `high` task of any project went before all ordinary work, so `high` meant two things |

Decisions 10 and 13 are the owner's own; the others were recommendations and are approved with the concept. First assignment: honeycomb and fanin are `top`, every
other project is `normal`.

## 1. Two steps

| | Step 1: hold | Step 2: choose |
|---|---|---|
| What | A start waits while the project's host is full | A project lists several hosts; the start goes to one with room |
| Gives | No more piling onto an overloaded host; the owner sees why a task waits; in `observe` mode, data before anything changes | The idle hosts take the work; one full or unreachable host no longer stops a project |
| Costs | Tasks wait while other hosts idle. One probe field, one judge, one wait reason, the views | Every allowed host needs the toolchain, an hc machine and a tunnel. Every place that reads the project's host must read the run's host (71 non-test Go files read a `.Host` field today; each must be checked). Cold caches on the second host |
| Needs | Nothing open: the health probe is on main | The readings of step 1 (tasks 1 to 3), not its hold |
| Risk | A wrong threshold holds work: hence `observe` first | A task lands where a tool is missing: hence the host check and the labels (section 4) |

Step 1 is useful alone and is the whole rule; step 2 only adds "on which host".

## 2. Where the numbers come from

| | fanind's own probe (recommended) | Prometheus |
|---|---|---|
| How | The `fanin host-probe` call of the health probe also prints `load` (the answer changes, so `faninmcp.Protocol` rises by one; a host with an older build prints none and is `unknown`); for `local`, fanind runs the same reader in process | fanind queries the Prometheus API; each host runs an exporter |
| Extra dependency | None: the ssh channel, the `fanin` binary and the 30 s tick already exist, and the version check already guarantees the reader matches | A Prometheus server, an exporter per host, a URL and a credential in the config, queries that follow the exporter's metric names |
| Source down | The probe failed, so the host is already not `up` and gets no start (RH-31). One cause, one reason | Every host loses its reading at once, while the hosts themselves are fine. All starts stop, or the rule must be switched off exactly then |
| Stale | A reading carries fanind's own clock; older than 3 probes (90 s) is `unknown` | A stopped exporter keeps answering with its last sample for up to the lookback (5 min by default); the scrape interval adds to the age |
| Linux and macOS | One reader per OS in the binary, with one meaning per field (below) | Two exporters with different metric names and meanings; fanind would carry both mappings anyway |
| Freshness | 30 s at most | Scrape interval plus query, typically 15 to 60 s |

Neither is fresh enough alone: the 1-minute load is an average that shows about two thirds of a new worker after
60 s, and a worker needs a minute or more before it builds anything. So the rule charges each start itself (section 3),
whatever the source. With that, 30 s is enough.

Prometheus stays the dashboard. fanind exports the readings it acts on (`fanin_host_load_per_core`,
`fanin_host_memory_available_bytes`, `fanin_host_full`), so the dashboard can show what the scheduler saw.

The reading, one meaning on both systems:

| Field | Linux | macOS |
|---|---|---|
| `os`, `arch` | `GOOS` and `GOARCH` of the host's binary | the same |
| `cores` | online CPUs | `hw.logicalcpu` |
| `load1` | `/proc/loadavg`: runnable tasks and tasks waiting for disk | `vm.loadavg`: runnable threads only, so a disk-bound host reads lower |
| `memory_available` | `MemAvailable` of `/proc/meminfo` (the kernel's estimate of what a new process can get) | free, inactive, purgeable and speculative pages; "free" alone is always small there |
| `memory_pressure` | not set | `kern.memorystatus_vm_pressure_level`: normal, warn, critical |
| `swap_out` | `pswpout` of `/proc/vmstat`, a counter | swapouts of the VM statistics, a counter |
| `cpu` | busy and total ticks of `/proc/stat`, counters | the host CPU ticks, counters |
| `disk_free`, `disk_total` | the filesystems of `workdir` and of each project's `worktree_dir` | the same |

The probe is stateless and prints counters; fanind takes the difference of two readings for the rates. A field the
reader cannot read is absent, never zero, and an absent judged field makes the reading `unknown`.

## 3. The rule

A host is `room`, `full` or `unknown`. It is judged by one pure function from the last readings, the live workers
in the store and the starts not yet settled.

| Measure | Full at | Room again at | Kind | Why |
|---|---|---|---|---|
| Live workers (all projects, from the store) | `max_workers` | below it | hard | Exact and without delay. Default: the sum of `max_parallel` of the host's projects, today's capacity. `local` is not in `hosts.yaml`: its key is `local_max_workers` in `fanin.yaml` |
| Free disk (`workdir`, `worktree_dir`) | below 10 GiB or 5 % | above 15 GiB and 8 % | hard | A full disk breaks every running worker, not only the new one |
| Memory available, after the charge | below 4 GiB or 10 %; macOS also pressure `warn` | above 6 GiB and 15 %, pressure `normal` | soft; hard below 5 % or at `critical` | A worker with its builds and tests needs a few GiB; below that the kernel kills something |
| Load per core (`load1 / cores`), after the charge | 1.0 | 0.7 | soft | At 1.0 every core has work waiting; more workers only make each one slower. Host A was at 3.1 |
| Swap-out rate | over 1 MiB/s in two readings in a row | none in two readings in a row | soft | Used swap is harmless; swap being written means memory is short now |
| CPU busy, pressure stall | shown only | | | CPU busy stops at 100 % and cannot tell 1x from 3x overload; pressure stall is not available on every kernel and not on macOS |

The numbers are reasoned starting values, not measured ones. `observe` mode records every start it would have held
(`host_load` events, the metrics above), so the owner sets them from a week of data before `enforce`.

- **Hard and soft.** A hard limit holds every start. A soft limit holds ordinary new work only (see Priority).
- **Hysteresis.** Two thresholds per measure. One reading over the upper one makes the host full at once; it has room
  again only after two readings in a row (60 s) under the lower one. Each change appends one `host_load` event with
  the measure, the value and the limit.
- **Settling.** A start counts as unsettled for 3 min (three time constants of the 1-minute load: it then shows
  95 % of the worker). Each unsettled start is charged 2 cores and 4 GiB on top of the reading, and a new start is
  allowed only while the charge that includes it stays under the limit: `(load1 + 2 x (unsettled + 1)) / cores < 1.0`.
  An idle 16-core host with enough memory takes 7 starts in one pass and then waits; without the
  charge every project would see the same idle host and all would start there.
- **One order per host.** When several projects wait for one host's free slot, the next start goes to the fix lane,
  then to the top-ranked projects, then to the others.
- **Rank.** A project file has `rank: top | normal`, default `normal`; any other value is a load error. Each project
  offers the one task its own pick order puts first, so inside a project `high`, `normal` and `low` stay as they
  are. Among the projects of one rank the slot goes to the offered task that has waited longest. Rank reserves
  nothing: when no top-ranked task can start (none ready, the project at its `max_parallel`, an active PR, a quota
  wait, no allowed host), a normal project gets the slot. Rank only orders waiters, so it acts in `enforce` and
  changes nothing in `off`; it passes no hold and ends no worker. Two consequences: a `high` task of a normal
  project waits behind an ordinary task of a top project, and a top backlog that never empties keeps the normal
  projects waiting on a full host; the 30-minute note then names them.
- **Priority.** A fix-lane task, a `high` task and the owner's start now prefer a host with room. When no allowed
  host has room they pass the soft holds, one per host and settling time, and never a hard limit (start now keeps
  its own rule and passes `max_workers` too, CH-63). These passes belong to the task, whatever its project's rank. A nudge to a live worker starts nothing and is never held. A
  handover's fresh run replaces a worker on the same host and passes the soft holds.
- **No silent wait.** A load wait is a planned wait like the quota wait: no state change, no run, no stalled-loop
  question. When a host has been full for 30 min with a task waiting, the owner gets one note naming the host, the
  measure and the count of waiting tasks; load from outside fanin does not clear by waiting.
- **Tie-break (step 2).** Among the allowed hosts with room: the lowest charged load per core; within 0.1 the fewest
  live workers; then the order of the project's list, so the first host stays the home with the warm caches.
- **Restart.** Readings and charges are in memory. After a restart every host is `unknown` until its first reading,
  and the unsettled starts are read again from the runs younger than 3 min.

## 4. What must hold on another host (step 2)

| Need | How it is met |
|---|---|
| Repo checkout | A remote clone is created and fed by fanind (`git init` and the mirror feed, RH-8); one mirror per host and project. `local` keeps its own clone. The same `path` and `worktree_dir` on every allowed host |
| Toolchain | A project key `host_check`, a shell command (for example the versions of its build tools). fanind runs it on each allowed host at start and when the host becomes `up`; `fanin doctor` prints one row per project and host. A host that fails is not allowed for that project, with the first output line as the reason. An unreadable check is `unknown`, never passed |
| Worktree and caches | The worktree is made on the chosen host. Build caches and dependency directories are per host and are not synced: the first run on a new host is slower. The tie-break keeps a project at home while it can |
| Credentials | A remote host holds no forge or git credential by design; delivery is `fanin_push`. The worker's own login must exist on every allowed host (a doctor row). Secrets a project's tests need are the owner's to place, and `host_check` can test for them. The quota gate stays per worker kind, not per host |
| Runtime | A project with any remote host in its list follows the remote rules for all of them: hc, Claude only, no `verify_run` (RH-32 to RH-34) |
| Labels and needs | Below |
| A running task never moves | The host is chosen at the task's first run, stored on the task and on the run (`runs.host` exists), and kept by every later run: handover, fix round, resume. It is released only when the reaper has removed the worktree. A task that continues a branch whose worktree still exists goes to that host. When the kept host is full or down the task waits and says so; nothing is copied between hosts |

**Labels and needs.** They work like the `runs-on` of a CI runner.

- A host has labels. `os:<goos>` and `arch:<goarch>` are measured by the probe and cannot be written in the config
  (a load error). All others (`docker`, `browser`, `gpu`, `fast-disk`, any name of `[a-z0-9][a-z0-9_.-]*`) are the
  owner's statement in `hosts.<name>.labels`; `local` gets its own under `local_labels` in `fanin.yaml`.
- A task has `needs`, a list of the same names. It is the union of three sources: the task's own
  (`fanin task add --needs docker,browser`, `fanin task edit --needs ...`, the same field in the API), the project's
  default `needs` for all its tasks, and the project's `needs_rules`, which map a task label to needs
  (`[{label: macos, needs: [os:darwin]}]`, the shape of `model_rules.labels`).
- A host is allowed for a task only when it has every needed label. It is a hard filter: no priority, start now or
  fix lane passes it. Among the allowed hosts the lowest charged load per core wins (section 3). A task without
  needs may start on every host of its project.
- Needs that no host of the project's list can meet are refused, naming the project, the missing label and the fix:
  at config load for the project's default needs and its rules, at `task add` and `task edit` for the task's own. An
  `os:` or `arch:` need is judged against the last reading; a host without a reading yet is not counted as missing
  it, and the task then waits for that reading.
- `fanin doctor` warns (it does not fail) when a stated label has a built-in check that fails on the host:
  `docker` (`docker info` exits 0) and `browser` (`chromium`, `chromium-browser` or `google-chrome` on PATH). Other
  labels have no check and stay the owner's word.

```yaml
# fanin.yaml
placement: {load: observe}
local_labels: [docker]
# hosts.yaml
hosts:
  a: {address: host-a, max_workers: 6, labels: [docker, gpu]}
# projects/alpha.yaml
rank: top                # default normal
hosts: [a, b]            # replaces host; "host: a" stays valid and means [a]
needs: [docker]          # default needs of every task
needs_rules: [{label: macos, needs: [os:darwin]}]
host_check: "go version && golangci-lint version"
```

## 5. What the owner sees

One new wait reason, `host_full`, in the words "full" and "has room", always with the measure and its limit. A host
that is not `up` keeps today's reason (wait kind `host`).

- **`fanin why`** (code `host_full`):
  - `task t12 waits: host A is full (load 3.1 per core, limit 1.0). It starts when host A has room.`
  - `task t12 waits: host A is full (2 GiB memory left, limit 4 GiB), host B is unreachable.`
  - `task t12 waits: its worktree is on host A, which is full (load 1.4 per core, limit 1.0). A started task never moves.`
  - `task t12 waits: it needs docker, only host B has it, and host B is full (6 of 6 workers).`
  - `task t12 waits: host A has given no load reading for 2 min.`
  - `task t12 waits: host A is full (6 of 6 workers). 2 tasks of top-ranked projects start before it.`
- **`fanin status`**, one line per host: `host A  full  load 3.1 per core  memory 12 %  disk 40 GiB  workers 6 of 6
  holds 4 tasks since 14:02`. In `observe` mode: `would hold 4 tasks`. A project's line and the Projects view show
  `top` next to a top-ranked project; `normal` is not shown.
- **Hosts view**: a chip per host (Has room, Full, Settling, No reading, Unreachable), the four numbers each next to
  its limit, the sentence "Full: load 3.1 per core, limit 1.0", "Holds 4 tasks since 14:02" with the tasks linked, and
  the age of the reading. The queue shows the chip `host A full` on a waiting task.
- **Events and notes**: `host_load` on each change, `queue_waiting` with kind `host_full` as for the other wait
  kinds (SF-31), and the 30-minute note.

## 6. Safety and failure paths

Rules: an unreadable reading is `unknown`, never `room`; `unknown` holds ordinary starts; no rule ends, stops or
moves a running worker; `placement.load: off` is exactly today's behaviour.

Scenario drafts (prefix `LD`; they move to `docs/dev/scenarios/LD-load-placement.md` with the PR that tests each):

**LD-1**
- Given: `placement.load: off`, or no `placement` block.
- Then: no reading gates a start and no `host_load` event is written; admission is unchanged.

**LD-2**
- Given: `enforce`, host A reads load 1.2 per core, a ready ordinary task of a project on host A.
- Then: no picker and no run starts; the task's wait kind is `host_full` and `fanin why` names host A, the measure,
  the value and the limit. After two readings at 0.6 the task starts on the next pass.

**LD-3**
- Given: host A is full at 1.2, then reads 0.9, 0.6, 0.9, 0.6, 0.6.
- Then: it stays full until the fifth reading; one `host_load` event to full and one to room, none between.

**LD-4**
- Given: an idle 16-core host and 10 ready tasks in three projects placed there.
- Then: 7 start in the first pass and 3 wait with `host_full`; with the clock moved 3 min and an idle reading, the
  rest start. The first to start is the fix-lane task, then the tasks of the top-ranked project, then the others by
  longest waiting, whatever the order of the project files.

**LD-5**
- Given: a reading without `memory_available`, one that is not the JSON reading, or one older than 90 s.
- Then: the host is `unknown`; no ordinary task starts there; the reason names the missing reading and its age.
  It is never judged as room.

**LD-6**
- Given: host A soft-full (load) and a fix-lane task, a `high` task and an ordinary task, all ready.
- Then: the fix-lane task starts, the `high` task starts once the settling time has passed, the ordinary task waits.
  With host A at `max_workers` or below the disk limit, none of the three starts.

**LD-7**
- Given: host A full and a gating task there whose PR turns red.
- Then: the fix nudge reaches its live worker; a handover's fresh run starts on host A. Neither waits on the load.

**LD-8**
- Given: host A full for 30 min on the manual clock with two tasks waiting.
- Then: one owner note names host A, the measure and the two tasks; no `stalled` question is raised (WD-13); a
  second note follows only after the host had room in between.

**LD-9**
- Given: `observe`, host A over a soft limit.
- Then: the task starts; one `host_load` event and the counter record that it would have been held.

**LD-10**
- Given: fanind restarts while host A is full and two runs there are 1 min old.
- Then: host A is `unknown` until its first reading, both runs count as unsettled, and nothing starts before.

**LD-11**
- Given: Linux and macOS fixtures of the reader's sources.
- Then: both parse to the same fields; macOS pressure `warn` makes the host full; a missing source leaves its field
  absent, never zero.

**LD-12** (step 2)
- Given: a project with `hosts: [a, b]`, A full, B with room.
- Then: the task starts on B; its worktree, run files and mirror feed use B's runner; the task and the run store B.

**LD-13** (step 2)
- Given: both at 0.3 per core; then A at 0.3 and B at 0.6.
- Then: the task goes to A both times (the list order on a near tie, the lower load otherwise).

**LD-14** (step 2)
- Given: a task that ran on B, parked with its worktree there, is resumed while B is full or unreachable and A idle.
- Then: it waits; `fanin why` says its worktree is on host B; no run starts on A. Once the reaper has removed the
  worktree, a later task on the same branch may start on A.

**LD-15** (step 2)
- Given: a project with `hosts: [a, b]` and the rule `macos` needs `os:darwin`; host A is linux with the label
  `docker` and has room, host B is darwin without labels and full; tasks t1 (no needs), t2 (label `macos`) and t3
  (own needs `docker`).
- Then: t1 and t3 start on A; t2 waits for B and never starts on A, also as a `high` or a fix-lane task. Adding a
  task with the needs `browser`, or with `docker` and `os:darwin` together, is refused, naming the label no host of
  the list has. A project file whose default needs or rule no host of its list can meet fails the config load,
  naming the project, the label and the fix. `labels: [os:linux]` in `hosts.yaml` fails the load.

**LD-16** (step 2)
- Given: `host_check` fails on B, cannot be read on C, passes on A.
- Then: B and C are not allowed for the project, each with its reason in `fanin doctor` and `fanin why`; tasks
  start on A only. An ssh failure during the check is `unknown`, never a pass. A host that states `docker` while
  `docker info` fails there gets a doctor warning, not a failure, and keeps the label.

**LD-17** (step 2)
- Given: every allowed host is full or not `up`.
- Then: the placement answer names no host and carries one reason per host; with `enforce` the task waits with
  these reasons, no stuck budget is spent and no run row is written. With `observe` and every host `up` but full, it
  starts on the one with the lowest charged load and the would-hold is recorded.

**LD-18**
- Given: host A with one free slot; ready tasks in project P (`rank: top`, waiting 1 min, priority `low`) and in
  projects Q and R (no `rank`, waiting 10 and 5 min, Q's task `high`); then a fix-lane task in R as well.
- Then: P's task starts first; on the next free slots Q's, then R's. With the fix-lane task present it starts
  before P's. A `rank` other than `top` or `normal` fails the config load, naming the project, the value and the fix.

**LD-19**
- Given: two top-ranked projects P1 and P2 and a normal project Q on host A; P1 holds a `high` task waiting 1 min
  and a `normal` one waiting 9 min, P2 a task waiting 5 min; then both P1 and P2 at their `max_parallel`.
- Then: P1's `high` task is P1's offer and P2's task starts first (5 min against 1 min). With both top projects at
  their `max_parallel`, Q's task takes the free slot at once and `fanin why` on a waiting top task names
  `slots_busy`, not the host.

**LD-20** (step 2)
- Given: a running fanind; `hosts.yaml` gains host C with all its keys, and a project's `hosts` gains `c`; then
  `fanin reload`. In a second case C's `tunnel_port` is already used, or C cannot be reached.
- Then: C gets its runner, tunnel, health probe and mirror without a restart, is `unreachable` until its first
  probe, and takes a start once it is `up`, has a reading and passes `host_check`. No live run on A or B is touched.
  In the second case the reload is refused, or C stays `unreachable` with its cause; the other hosts are unchanged.
  A changed `workdir` of a wired host is still named restart-only.

## 7. Tasks

Each is one PR and ships its part of the spec (`docs/dev/spec/placement.md`), its scenarios and the user docs. A PR
that adds or moves a file of `internal/sched` updates `docs/dev/spec/sched-files.md`. The owner tasks fanin-1608 and
fanin-875-rh-enable are on main, so nothing outside this table is needed.

Two chains run in parallel: **load** (1, 2, 3, then 4 and 5) and **hosts** (6 and 7 at once, then 10 and 11); task 8
joins them. "Needs" lists only what the code needs, never a mere overlap of files.

| # | PR | Builds | Model | Needs |
|---|---|---|---|---|
| 1 | `feat(hostload)`: the reading | `internal/hostload`: the reading with `os` and `arch`, the Linux and macOS readers from fixtures; `hosthealth.Answer` and `fanin host-probe` carry `load`; `faninmcp.Protocol` rises; the ADR. LD-5 (parsing), LD-11 | sonnet | none |
| 2 | `feat(hostload)`: the judge | The pure function: thresholds as constants, hysteresis, the charge, hard and soft, the order of waiters with the project rank. LD-3, the arithmetic of LD-4, LD-6, LD-18, LD-19 | opus | 1 |
| 3 | `feat(fanind)`: readings, `observe`, the seam | The health monitor keeps each host's reading (in process for `local`); `placement.load`, `hosts.<name>.max_workers` and the project's `rank` with schema and reload class; `host_load` events, the metrics; the seam: `fill` asks one placement answer (host, or none with a reason per host) before the pick and books the charge at the start. LD-1, LD-9, LD-10 | opus | 2 |
| 4 | `feat(sched)`: `enforce` | An answer without a host holds the start: wait kind `host_full`, the `why` sentence, the passes of fix lane, `high`, nudges and handover, the rank order between projects, the 30-minute note, no stalled question. LD-2, LD-4 to LD-8, LD-18, LD-19 | opus | 3 |
| 5 | `feat(ui)`: the host's load | Snapshot fields (`openapi.yaml` first), the `fanin status` line, the Hosts view, the queue chip, the project's rank | sonnet | 3 |
| 6 | `feat(config)`: several hosts, labels, needs | `hosts` on a project (`host` stays valid), `hosts.<name>.labels`, `local_labels`, the project's `needs` and `needs_rules`, `host_check`; the load rules; the function that gives a task's needs; the doctor rows `host-toolchain` (per project and host) and `host-label`. Load part of LD-15, LD-16 | sonnet | none |
| 7 | `refactor(sched)`: the run's host | Worktree, run files, verify, delivery, mirror and reaper read the task's host, not the project's; `tasks.host` (one migration), set at the first run and released by the reaper. No behaviour change with one host, proven by the existing RH tests | opus | none |
| 8 | `feat(sched)`: choose the host | The placement answer over several hosts: the allowed hosts of a task (needs, host check, health, the kept host), the tie-break, the per-host reasons. LD-12 to LD-14, the run part of LD-15 and LD-16, LD-17 | opus | 3, 6, 7 |
| 9 | `feat(ui)`: hosts of a project | A project's hosts, a host's labels and a task's host and needs in the views, the per-host reasons | sonnet | 8 |
| 10 | `feat(fanind)`: a reload adds a host | A new host in `hosts.yaml` and a host added to a project's `hosts` are wired by `fanin reload`: runner, tunnel, health probe, mirror. LD-20 | opus | 6 |
| 11 | `feat(task)`: needs on a task | `needs` on a task (one migration), `fanin task add --needs`, `task edit --needs`, the API field, the refusal of needs no host of the project has. The task-add part of LD-15 | sonnet | 6 |

**What task 8 needs of task 4: no code.** Task 3 already asks the placement answer in `fill`; task 8 only changes
how that answer is made (several candidates instead of one), and task 4 only changes what an answer without a host
does (hold instead of record). So 8 does not wait for 4. Until 4 is merged a project with several hosts chooses the
host with the most room and never holds, which is `observe`.

**Shortest path** to "a project lists several hosts and a start goes to one with room": 1, 2, 3 in a row, 6 and 7
beside them from the first day, then 8. Six PRs, the longest row is four (1, 2, 3, 8). Tasks 4, 5, 9, 10 and 11 are
not on it.

**Allowed paths.** Every task: `docs/dev/spec/**`, `docs/dev/scenarios/**`, `docs/dev/scenarios.md`, `docs/user/**`,
`scripts/scenario-open.txt`, `quality/**`. In addition:

| # | Paths |
|---|---|
| 1 | `internal/hostload/**`, `internal/hosthealth/**`, `cmd/fanin/cmd_hostprobe*.go`, `cmd/fanin/testdata/**`, `pkg/faninmcp/**`, `docs/dev/adr/**` |
| 2 | `internal/hostload/**`, `internal/model/**` |
| 3 | `cmd/fanind/**`, `internal/hosthealth/**`, `internal/hostload/**`, `internal/config/**`, `config/**`, `internal/metrics/**`, `internal/model/**`, `internal/store/**`, `internal/sched/**` |
| 4 | `internal/sched/**`, `internal/hostload/**`, `internal/model/**`, `internal/api/**`, `cmd/fanind/**` |
| 5 | `docs/dev/openapi.yaml`, `internal/api/**`, `internal/fleet/**`, `internal/model/**`, `cmd/fanin/**`, `scripts/render/**`, `internal/render/**` |
| 6 | `internal/config/**`, `config/**`, `internal/doctor/**`, `internal/model/**`, `cmd/fanin/**`, `cmd/fanind/**` |
| 7 | `internal/sched/**`, `internal/worktree/**`, `internal/verify/**`, `internal/mirror/**`, `internal/store/**`, `internal/model/**`, `cmd/fanind/**` |
| 8 | `internal/sched/**`, `internal/hostload/**`, `internal/model/**`, `internal/api/**`, `internal/doctor/**`, `cmd/fanind/**` |
| 9 | `docs/dev/openapi.yaml`, `internal/api/**`, `internal/fleet/**`, `internal/model/**`, `cmd/fanin/**`, `scripts/render/**`, `internal/render/**` |
| 10 | `cmd/fanind/**`, `internal/config/**`, `internal/reload/**`, `internal/hosthealth/**`, `internal/hosttunnel/**`, `internal/mirror/**`, `internal/sched/**` |
| 11 | `internal/store/**`, `internal/model/**`, `internal/api/**`, `internal/owner/**`, `docs/dev/openapi.yaml`, `cmd/fanin/**`, `pkg/faninmcp/**` |

### Adding a further host quickly

Today a new host costs a restart of `fanind`, twice over:

| Key | On `fanin reload` today |
|---|---|
| `hosts.<name>.address`, `observe` | live |
| `hosts.<name>.fanin_path`, `workdir`, `tunnel_port`, `mirror_dir`, `control_master` | restart-only: the old value is kept and named in the answer |
| a new `hosts.<name>` entry | accepted, but its runner and tunnel are wired only at start; a `loop: fanin` project on it is `ErrRemoteHost` until the restart |
| a project's `host` | restart-only |

A live reload is possible: the runner, the tunnel, the health probe and the mirror are each made per host in a loop
at start, and none is shared between hosts. Task 10 runs that loop for a host that is new. What stays restart-only:
the five keys of a host that is already wired, since live runs hold its paths and its tunnel. In a project's `hosts`
list an added host is live; a host is removed live only when no task of the project is kept on it, else the reload
is refused naming the tasks. `labels`, `local_labels`, `max_workers`, `needs`, `needs_rules`, `rank` and `host_check` are
live.

With tasks 6 and 10 a further host is: install `fanin` at `fanin_path`, `hc machine add`, one entry in `hosts.yaml`,
the name in each project's `hosts`, `fanin reload`, `fanin doctor`. Doctor then says per host and project whether
it can take work:

- `remote-host` (exists): ssh without a prompt, the protocol number, `fanin_path`, `workdir`, hc, the tunnel.
- `host-toolchain` (task 6), one row per project and allowed host: the project's `host_check` run on that host. A
  failure names the project, the host and the first output line; the host is not allowed for that project until the
  check passes. An unreadable check is a failure of the row, never a pass.
- `host-label` (task 6), one row per host: a warning for a stated `docker` or `browser` whose check fails.

## Not in this concept

- Moving a live run or a parked worktree between hosts.
- Syncing caches between hosts.
- Headless runs (picker, review) and verify runs on remote hosts; they stay on the control host and are not judged.
- A `prefers` list on a task (labels a host should have but need not): decided against for now; `needs` is a hard
  filter and the load decides among the allowed hosts.
- Per-project weights of a worker. One charge for every worker until `observe` shows it is too coarse.
