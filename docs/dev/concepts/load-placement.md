# Load-aware placement: a task starts on a host that has room

Status: concept, nothing built. Owner's question: a dashboard shows the load of every worker host; can fanin use
that to decide where a new task starts? Short answer: yes, in two steps, with numbers fanind reads itself.

It builds on, and does not redo:

- Remote hosts over ssh ([remote-hosts](../spec/remote-hosts.md), [ADR-0027](../adr/0027-remote-hosts-over-ssh.md)):
  the host runner, the reverse tunnel, the mirror feed and `fanin_push`.
- The health probe and its gate (remote-hosts, Health, RH-28 to RH-31; owner task fanin-1608, not built on
  `origin/main`): one ssh call per host every `HostProbeEvery` (30 s), and no start on a host that is not `up`.
- The enabling of remote `loop: fanin` projects (owner task fanin-875-rh-enable): until it lands,
  `loop-fanin-local-host` refuses them and only `local` runs workers.
- Owner task fanin-1113 is named in the request but appears in no doc or PR of the repository; nothing here
  depends on it.

## Today

Checked on `origin/main`:

- A project has exactly one `host` ([config](../spec/config.md#hostsyaml)), a restart-only key.
- A host's capacity is the sum of `max_parallel` of its projects (`capacityOf`, `cmd/fanind/capacity.go`). It is
  recorded for the stats and shown in the Hosts view; no start reads it.
- Admission counts slots per project ([sched-admission](../spec/sched-admission.md)). Nothing reads CPU, memory,
  load or disk, and two projects on one host know nothing of each other.
- Seen in operation: host A at load 49 on 16 cores (3.1 per core) while hosts B and C were nearly idle.

## Decisions

| # | Decision | Recommendation | Alternative, and why not |
|---|---|---|---|
| 1 | Order | Step 1 (hold on an overloaded host), then step 2 (several allowed hosts) | Step 2 alone: it needs step 1's readings and rule anyway |
| 2 | Source of the numbers | fanind's own probe, as a `load` block in the health probe's answer | Prometheus: a second way to fail and a staler number (section 2) |
| 3 | Source down or stale | No ordinary start on that host (fail closed); fix lane and high priority pass up to the hard limits | Start anyway: that is today's behaviour, and it is what overloaded host A |
| 4 | Measures that hold a start | Load per core, available memory, swap-out rate, free disk, live workers | CPU busy and pressure stall are shown, not judged (section 3) |
| 5 | Thresholds | Built-in constants; per host only `max_workers`; `placement.load: off, observe, enforce`, first release `observe` | A threshold key per measure and host: nobody has data to set them yet |
| 6 | Burst of starts | Each start is charged 2 cores and 4 GiB for 3 min | A fixed gap between starts: 5 tasks on an idle 16-core host would take 15 min |
| 7 | Which host of several | The lowest charged load per core; near ties go to the first in the project's list | First in the list with room: host A runs full before B gets anything |
| 8 | Never starve | Fix lane, `high` and start now pass the soft holds, one per host and settling time; an owner note after 30 min full | A forced start after a wait: load from outside fanin does not clear by waiting |
| 9 | Running task | Never moves. The host is fixed at the first run and kept while its worktree exists | Move a parked task: its unpushed work lives only on that host |
| 10 | Platform needs | Host labels (`os:`, `arch:` from the probe, more in `hosts.yaml`) matched against task labels by a project rule | A host name on the task: the queue should not know host names |
| 11 | Paths on several hosts | The same `path` and `worktree_dir` on every allowed host | A per-host path map: add it when a real setup needs it |
| 12 | ADR | One, with the first code PR: own probe against Prometheus | None: decision 2 is a real tradeoff |
| 13 | Order between projects (decided, owner 2026-12-24) | A project has a `rank`, `top` or `normal` (default). On a host's free slot: fix lane, then top-ranked projects, then the rest; one rank shares by longest waiting | Priority across projects (the first draft): a `high` task of any project went before all ordinary work, so `high` meant two things |

Decision 13 is the owner's; the others are recommendations. First assignment: honeycomb and fanin are `top`, every
other project is `normal`.

## 1. Two steps

| | Step 1: hold | Step 2: choose |
|---|---|---|
| What | A start waits while the project's host is full | A project lists several hosts; the start goes to one with room |
| Gives | No more piling onto an overloaded host; the owner sees why a task waits; in `observe` mode, data before anything changes | The idle hosts take the work; one full or unreachable host no longer stops a project |
| Costs | Tasks wait while other hosts idle. One probe field, one judge, one wait reason, the views | Every allowed host needs the toolchain, an hc machine and a tunnel. Every place that reads the project's host must read the run's host (66 non-test Go files read a `.Host` field today; each must be checked). Cold caches on the second host |
| Needs | fanin-1608 for remote hosts; `local` works without it | Step 1, and fanin-875-rh-enable |
| Risk | A wrong threshold holds work: hence `observe` first | A task lands where a tool is missing: hence the host check (section 4) |

Step 1 is useful alone and is the whole rule; step 2 only adds "on which host".

## 2. Where the numbers come from

| | fanind's own probe (recommended) | Prometheus |
|---|---|---|
| How | The `fanin host-probe` call of the health probe also prints `load`; for `local`, fanind runs the same reader in process | fanind queries the Prometheus API; each host runs an exporter |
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
| Live workers (all projects, from the store) | `max_workers` | below it | hard | Exact and without delay. Default: the sum of `max_parallel` of the host's projects, today's capacity |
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
| Platform | A host has labels: `os:<goos>` and `arch:<goarch>` from the probe, more from `hosts.yaml`. A project rule maps a task label to the host labels it needs (`placement.labels: [{label: macos, needs: [os:darwin]}]`, the shape of `model_rules.labels`). A rule no allowed host can meet is a load error |
| A running task never moves | The host is chosen at the task's first run, stored on the task and on the run (`runs.host` exists), and kept by every later run: handover, fix round, resume. It is released only when the reaper has removed the worktree. A task that continues a branch whose worktree still exists goes to that host. When the kept host is full or down the task waits and says so; nothing is copied between hosts |

```yaml
# hosts.yaml
hosts:
  a: {address: host-a, max_workers: 6, labels: [gpu]}
# projects/alpha.yaml
rank: top                # step 1; default normal
hosts: [a, b]            # replaces host; "host: a" stays valid and means [a]
host_check: "go version && golangci-lint version"
# fanin.yaml
placement: {load: observe}
```

## 5. What the owner sees

One wait reason, `host_full`, in the words "full" and "has room", always with the measure and its limit.

- **`fanin why`** (code `host_full`):
  - `task t12 waits: host A is full (load 3.1 per core, limit 1.0). It starts when host A has room.`
  - `task t12 waits: host A is full (2 GiB memory left, limit 4 GiB), host B is unreachable.`
  - `task t12 waits: its worktree is on host A, which is full (load 1.4 per core, limit 1.0). A started task never moves.`
  - `task t12 waits: it needs macos, only host B has it, and host B is full (6 of 6 workers).`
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
- Given: a task labelled `macos`, a rule that needs `os:darwin`, hosts A (linux) and B (darwin, full).
- Then: it waits for B and never starts on A. A rule that no host of the list can meet fails the config load,
  naming the project, the label and the fix.

**LD-16** (step 2)
- Given: `host_check` fails on B, cannot be read on C, passes on A.
- Then: B and C are not allowed for the project, each with its reason in `fanin doctor` and `fanin why`; tasks
  start on A only. An ssh failure during the check is `unknown`, never a pass.

**LD-17** (step 2)
- Given: every allowed host is full or not `up`.
- Then: the task waits with one reason per host; no stuck budget is spent and no run row is written.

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

## 7. Tasks

Each is one PR and ships its part of the spec (`docs/dev/spec/placement.md`), its scenarios and the user docs.
Tasks 1 to 5 are step 1.

| # | PR | Builds | Model | Allowed paths | Needs |
|---|---|---|---|---|---|
| 1 | `feat(hostload)`: the reading | `internal/hostload`: the reading, the Linux and macOS readers from fixtures; `fanin host-probe` prints `load`; the ADR. LD-5 (parsing), LD-11 | sonnet | `internal/hostload/**`, `cmd/fanin/cmd_hostprobe*.go`, `cmd/fanin/testdata/**`, `docs/dev/adr/**`, `docs/dev/spec/placement.md`, `docs/dev/scenarios/**`, `docs/dev/scenarios.md` | fanin-1608 for the probe command; the readers do not |
| 2 | `feat(hostload)`: the judge | The pure function: thresholds as constants, hysteresis, the charge, hard and soft, the order of waiters with the project rank. LD-3, the arithmetic of LD-4, LD-6, LD-18 and LD-19 | opus | `internal/hostload/**`, `internal/model/**`, `docs/dev/spec/placement.md`, `docs/dev/scenarios/**` | 1 |
| 3 | `feat(fanind)`: readings, `observe` | The probe loop keeps the readings (in process for `local`); `placement.load`, `hosts.<name>.max_workers` and the project's `rank` with schema and reload class; `host_load` events, the metrics. LD-1, LD-9, LD-10 | sonnet | `cmd/fanind/**`, `internal/config/**`, `config/**`, `internal/metrics/**`, `internal/model/**`, `internal/store/**`, `docs/dev/spec/**`, `docs/user/configuration.md`, `docs/dev/scenarios/**` | 2 |
| 4 | `feat(sched)`: `enforce` | The gate in `fill` before the pick, wait kind `host_full`, the `why` sentence, the passes of fix lane, `high`, nudges and handover, the 30-minute note, no stalled question, the rank order between projects. LD-2, LD-4 to LD-8, LD-18, LD-19 | opus | `internal/sched/**`, `internal/model/**`, `internal/api/why.go`, `internal/api/waiting.go`, `internal/api/wire/**`, `cmd/fanind/**`, `docs/dev/spec/**`, `docs/user/operation.md`, `docs/dev/scenarios/**` | 3; fanin-1608 for remote hosts |
| 5 | `feat(ui)`: the host's load | Fleet and snapshot fields (`openapi.yaml` first), `fanin status` line, the Hosts view, the queue chip, the project's rank | sonnet | `docs/dev/openapi.yaml`, `internal/api/**`, `cmd/fanin/**`, `scripts/render/**`, `docs/dev/spec/ui.md`, `docs/dev/spec/api.md`, `docs/user/operation.md`, `docs/dev/scenarios/**` | 3; text of 4 |
| 6 | `feat(config)`: several hosts | `hosts` on a project (`host` stays valid), host labels, `placement.labels`, `host_check`, the load rules, doctor rows. Load part of LD-15, LD-16 | sonnet | `internal/config/**`, `config/**`, `internal/doctor/**`, `cmd/fanin/**`, `docs/dev/spec/**`, `docs/user/configuration.md`, `docs/dev/scenarios/**` | fanin-875-rh-enable |
| 7 | `refactor(sched)`: the run's host | Worktree, run files, verify, delivery, mirror and reaper read the run's host, not the project's; `tasks.host` (one migration). No behaviour change with a list of one, proven by the existing RH tests | opus | `internal/sched/**`, `internal/worktree/**`, `internal/verify/**`, `internal/mirror/**`, `internal/store/**`, `internal/model/**`, `cmd/fanind/**`, `docs/dev/spec/**` | 6 |
| 8 | `feat(sched)`: choose the host | Allowed hosts of a task (labels, host check, state), the tie-break, the kept host, the multi-host reasons. LD-12 to LD-17 | opus | `internal/sched/**`, `internal/hostload/**`, `internal/model/**`, `internal/api/why.go`, `internal/api/waiting.go`, `cmd/fanind/**`, `docs/dev/spec/**`, `docs/user/operation.md`, `docs/dev/scenarios/**` | 4, 7 |
| 9 | `feat(ui)`: hosts of a project | A project's hosts and a task's host in the views, the per-host reasons | sonnet | `docs/dev/openapi.yaml`, `internal/api/**`, `scripts/render/**`, `docs/dev/spec/ui.md`, `docs/user/operation.md`, `docs/dev/scenarios/**` | 8 |

## Not in this concept

- Moving a live run or a parked worktree between hosts.
- Syncing caches between hosts.
- Headless runs (picker, review) and verify runs on remote hosts; they stay on the control host and are not judged.
- Per-project weights of a worker. One charge for every worker until `observe` shows it is too coarse.
