## Host placement

The hosts a worker may live on ([`spec/placement.md`](../spec/placement.md), [ADR-0034](../adr/0034-own-load-probe.md)).
The scheduler asks a placement for the host of every start (LD-1), which chooses among the allowed hosts by their live
workers for their cores (LD-12, LD-13, LD-15 to LD-17); no load reading judges a start. What the owner sees of the
placement is in ST-10 and the Hosts view.

**LD-1**
- Given: no `placement` block in the config.
- Then: no reading gates a start, no `host_load` event is written and nothing is counted; `os` and `arch` of each host
  are kept. A project that still names `placement` or `rank` fails the config load, naming the key.
- Every start is asked for its host. For a project with one host the answer is the task's kept host, else the
  project's; admission is unchanged.
- The scheduler asks before the pick and again right before the run is written; the second answer binds and its start
  is booked in the same step. A task without a host in the answer gets no picker and no run, and the ready task behind
  it starts in the same pass: in `fill`, the fix lane, start now and the lane of a paused project. An answer that cannot
  be given and names no host fails the step, naming the task and the project; beside a host it is logged and the start
  proceeds. A plan task starts no run and is not placed.
- Source: —. Test: `internal/sched` `TestPlacementAnswersTheProjectsHost`, `TestPlacementIsAskedBeforeAndAfterThePick`,
  `TestATaskWithoutAHostLetsTheNextOneStart`, `TestAPlanTaskIsNotPlaced`, `TestPlacementErrors`,
  `TestTheRunStartsOnTheAnswersHost`. Mark: CHANGES (new).

**LD-5**
- A host of an older `fanin` stays `up` without a platform and gets no `--disk`; an upgraded one gets it on the next
  probe; a failed probe forgets the last answer. A probe answer without `os` or `arch` tells nothing about the host's
  platform. The host-probe command names this host's OS, architecture and cores and measures the filesystems it is
  asked about; a path that does not exist yet is measured at its nearest existing parent.
- Source: —. Test: `internal/hosthealth` `TestLD5AnOlderHostStaysUpAndIsNeverAskedForDisks`,
  `TestLD5AnUpgradedHostIsAskedForDisksOnTheNextProbe`, `TestLD5AFailedProbeForgetsTheLastAnswer`,
  `TestLD5DiskOfAPathNotThereYetIsItsNearestParents`, `TestLD5NoLoadOfAHostThatIsNotProbed`,
  `TestLD5EveryListedHostIsAskedForItsProjectsDisks`; `cmd/fanin` `TestRH28HostProbe`; `pkg/faninmcp`
  `TestLD5RH43RaisedTheProtocolOnly`. Mark: CHANGES (new).

**LD-10**
- Given: `fanind` restarts while two runs on host A are 1 min old.
- Then: those runs count as workers of A as soon as the store is open; a later run of a task stays on its host. A
  remote host takes no start of any kind until its first probe says `up` (RH-31).
- Source: —. Test: `internal/store` `TestLD10HostRuns`; `internal/sched` `TestLD13TheSpreadWeighsTheWorkersByTheCores`.
  Mark: CHANGES (new).

The host a task keeps ([`spec/kept-host.md`](../spec/kept-host.md)), hosts, labels and needs
([`spec/placement.md`](../spec/placement.md)) and the doctor rows of a listed host
([`spec/remote-hosts.md`](../spec/remote-hosts.md#doctor-rh-29)) and the choice of a new task's host
([`spec/placement.md`](../spec/placement.md#the-choice)).

**LD-12**
- Given: a project with `hosts: [a, b]`, both up; two ready tasks.
- Then: the first starts on A, the second on B, each with its worktree and run files over its own host's runner, and
  the task and the run store the host. A start that waits for its picker counts on its host, so two starts of one
  pass take two hosts. `local` in the list is a host like the others. A later run of a task stays on its host.
- With A not `up` every new task starts on B and the project is not held; the tasks kept on A wait.
- Every listed host is wired: a listed host without a runner fails the start, naming the project and the host; the
  temp sweep covers every listed host; the capacity of each listed host counts the project's `max_parallel`, and
  the placement list has one entry per host.
- A project with one host behaves as before (LD-1).
- Every listed host gets its tunnel, probe, run-file host and scheduler entry.
- Source: concept load-placement. Test: `internal/sched` `TestLD12TwoTasksOfOneProjectRunOnTwoHosts`,
  `TestLD12OneHostDownNeverStopsTheProject`, `TestLD12EveryListedHostMustBeWired`,
  `TestLD12TheTempSweepListsEveryListedHost`; `cmd/fanind` `TestCapacityOfAProjectOnSeveralHosts`,
  `TestPlacement`, `TestLD12EveryListedHostIsWired`. Mark: CHANGES (new).

**LD-13**
- Given: hosts A and B with live workers; then A with 8 cores and B with 4.
- Then: the new task goes to the host with the fewer live workers, on a tie to the first of the list. With the cores
  of both known the workers count per core (2 on A against 1 on B is a tie, 2 against 2 goes to A); with the cores of
  one unknown the plain count decides. The cores of the control host are its own count, those of a worker host what
  its `fanin host-probe` last told.
- The answer names every host: the chosen one without a reason, the others with `not_best` and both counts,
  `kept_elsewhere`, `not_up`, `no_mirror` or `worker_kind` (a task whose next run is `opencode`, also by quota
  fallback, stays on the control host). A live count that cannot be read is an error, never zero.
- Source: concept load-placement. Test: `internal/sched` `TestLD13LeastLoaded`,
  `TestLD13TheSpreadWeighsTheWorkersByTheCores`, `TestLD13TheAnswerNamesEveryHost`,
  `TestLD13AQuotaFallbackToOpencodeStaysOnTheControlHost`; `cmd/fanind` `TestHostCores`, `TestHostPlatform`,
  `TestSchedDepsWireTheSpread`. Mark: CHANGES (new).

**LD-17**
- Given: a project with `hosts: [a, b]`; A is down and B has no mirror; then both down; then both not probed yet.
- Then: the task stays queued without a picker call or a run row, `fanin why` names the reason of each host, and it
  starts once a host is allowed again. With no host up the project is held as a one-host project is (RH-5); a host
  whose health is unknown is not up. A mirror that is missing names its `git clone --bare`; one that cannot be read
  is an error text of its own, never "present". Without the mirror of the project's first host no host takes a
  task, the control host included. A project without tasks is held by the same rule.
- The wait is of kind `host` when a host that is not up is a cause, else `host_full`, and `fanin why` says per host what
  it lacks, or that the worktree of a started task is there. The short reason of a started task names its own host only.
  It raises no stalled loop. A live count that cannot be read is an error and no host.
- Source: concept load-placement. Test: `internal/sched` `TestLD17NoHostUpHoldsTheProject`,
  `TestLD17NoHostAllowedKeepsTheTaskQueued`, `TestLD17TheFirstHostsMirrorIsNeededForEveryHost`,
  `TestLD17ATaskNoHostTakesSpendsNoPicker`, `TestLD12AProjectWithoutTasksIsHeldOnlyWithNoHostUp`,
  `TestLD17HostWaitText`, `TestLD17TheShortReasonOfAKeptTaskNamesOnlyRealReasons`,
  `TestLD17ProjectWhoseTasksWaitForHostsIsNotStalled`; `cmd/fanind` `TestHostMirror`; `internal/model`
  `TestLD17HostSkip`; `internal/api` `TestWhyRouteWaits`. Mark: CHANGES (new).

**LD-14**
- Given: a task whose first run started on host B, and later a project whose configured host is A, also after a restart.
- Then: the first run stored B on the task and the run, and every later run (handover, resume) uses B. While B is
  down the task waits; a B that is no longer configured holds it with `host B is not configured`. No run starts on A.
  A task that continues a branch with an open worktree on B starts on B, if the project still lists B. Once the reaper has removed the worktree and its
  branch the host is released and the next run may start on A; a failed removal keeps it.
- A host that the store refuses to write gets no worktree and no run.
- Two tasks of one project on A and B with the same `path` and `worktree_dir`: git, guard, stop check, push, skills and
  removal of each reach only its own host. The stop check of a remote task compares with `origin/<branch>` and names
  `fanin_push`, that of a local one compares with the upstream and names `git push`. A path of a project that lists a
  worker host, also with `local` first, whose host cannot be told is an error, never a local run.
- The owner path list a companion widening reads (SC-38) comes from the clone on the task's host.
- What `fanind` reads for itself stays on the project's host, wherever the task runs.
- A handover starts on the host of its task unasked of the placement and books its start.
- Migrating a store with running tasks fills the host from the newest run. A task left without one, with a worktree or
  local branch still open, keeps the host of its newest run that launched, `local` for the control host; a run that
  never launched proves no host. A task whose rows are released, or without a launched run, stays free.
- Source: concept load-placement. Test: `internal/store/task_host_test.go`, `internal/sched/task_host_test.go`,
  `internal/sched` `TestLD14AStartedTaskWaitsForItsHost`, `TestLD14AHostThatCannotBeStoredGetsNoWorktree`,
  `TestTheRunStartsOnTheAnswersHost`, `TestScopeCompanionReadsSC38`, `internal/verify` `TestVerifyRunsOnTheTasksHost`,
  `internal/guard` `TestStopAsksTheTasksHost`, `cmd/fanind/task_host_test.go`. Mark: CHANGES (new).

**LD-15**
- Given: a project with `hosts: [a, b]`; host a states `docker`, host b `gpu`.
- Then: default needs or a rule that no one host of the list can meet fail the config load, naming the project, the
  label and the fix; an `os:` or `arch:` need does not. `labels: [os:linux]`, an upper-case or spaced label, a
  `needs_rules` entry without needs, `host` beside `hosts`, an unknown host, an empty or repeated list and two hosts
  with one `mirror_dir` fail the load. A valid file loads, `TaskNeeds` returns the union, and `host: a` loads as
  `hosts: [a]`.
- A task whose label needs `docker` starts only on the host that states it, also as a `high` or a fix-lane task; with
  that host down it waits, spends no run row, and the task behind it starts in the same pass. An `os:` or `arch:` need is
  judged by what the host's own `fanin host-probe` told; a worker host without a reading is not allowed yet, and its
  first platform wakes the scheduler. The platform of the control host is known from the start of `fanind`. The one
  host of a project is judged too.
- Source: —. Test: `internal/config` `TestLD15HostsList`, `TestLD15Needs`, `TestLD15ReloadClasses`; `internal/sched`
  `TestLD15OnlyAHostWithEveryNeededLabelTakesTheTask`, `TestLD15ATaskNoHostSuitsIsSkipped`; `cmd/fanind`
  `TestLD15TheFirstPlatformWakesTheScheduler`, `TestHostPlatform`. Mark: CHANGES (new).

**LD-16**
- Given: `host_check` passes on A, fails on B and cannot be read on C.
- Then: `fanin doctor` prints three `host-toolchain` rows with their reasons; an ssh failure or a timeout is a
  failure, never a pass. A stated `docker` whose check fails is a `host-label` warning, not a failure, and the label
  stays.
- Tasks start on A only: a failed check names its first output line, an ssh failure or an unreadable answer is unknown,
  and neither is allowed. `fanind` runs the check when the host becomes up, forgets the result while it is down or when
  the command changed, and runs one that did not pass again after 5 min. A new result wakes the scheduler.
- Source: —. Test: `internal/doctor` `TestLD16HostToolchain`, `TestLD16HostLabel`; `internal/sched`
  `TestLD16OnlyAHostThatPassedTheCheckTakesATask`; `cmd/fanind` `TestLD16TheCheckRunsWhenTheHostComesUp`,
  `TestLD16AFailedOrUnknownCheck`, `TestLD16TheLoopChecksEachHost`,
  `TestLD16TheDaemonWiresTheHostChecks`. Mark: CHANGES (new).

**LD-21**
- Given: a project with two hosts in its list, one of which has a `host_paths` entry with its own clone and worktree
  dir.
- Then: a task works below the paths of its host, a host without an entry below the project's own. What fanind reads for
  itself, `instructions_file` included, takes the entry of `local`, else the project's own. An entry of a host that is not listed, a relative path and
  a clone another project has on another host are refused; a change of an entry needs a restart. On one host an entry
  gives no two projects the same clone, a clone or worktree dir inside the other's clone, or the same worktree names; a
  shared worktree dir with two clone names loads, and so does every pair without `host_paths` that loaded before.
- Source: —. Test: `internal/config` `TestLD21HostPaths`, `TestLD21NoTwoProjectsShareTheDirsOfAHost`, `internal/sched`
  `TestLD21EachTaskWorksBelowItsHostsClone`, `TestLD21TheInstructionsFileIsReadInTheControlHostsClone`,
  `cmd/fanind` `TestLD21FanindReadsTheControlHostsClone`. Mark: CHANGES (new).

**LD-25**
- Given: on host A one working run, one of a gating task and one of a task that waits for the owner; two working runs
  stored without a host.
- Then: `store.HostRuns` marks a run whose task gates, merges, is parked or waits for the owner as holding no slot;
  the working runs hold theirs, and a run without a host belongs to this host.
- Source: —. Test: `internal/store` `TestLD25HostRunsHoldSlot`. Mark: CHANGES (new).

**LD-26**
- Given: a queued task that may not run on host A: of a project that does not list A, with a label A lacks, kept on
  another host, continuing a branch whose open worktree is on another host of its project, an `opencode` worker on a
  remote host, or of a project whose host_check has not passed on A.
- Then: `sched.Deps.Unfit` refuses A for each of them and allows the rest; the task whose worktree is on this host is
  this host's work.
- Source: —. Test: `internal/sched` `TestLD26UnfitFiltersAHost`. Mark: CHANGES (new).

**LD-32**
- Given: two live runs whose tasks are gating (or paused, waiting for the owner, after their merge) on host A; then two
  working runs as well.
- Then: only the working runs hold a place; a live run whose task cannot be read counts as a worker.
- Source: —. Test: `internal/store` `TestLD32AHostRunWithoutItsTask`; `internal/sched`
  `TestLD13TheSpreadWeighsTheWorkersByTheCores`. Mark: CHANGES (new).

**LD-33**
- Given: a project on hosts A and B whose next run is of a kind with `endpoint.host: B`; then B is not up, or the
  pinned host is one no project host is; a project on A alone with that kind; a task kept on A; a handover on A.
- Then: every new task starts on B, however busy. Otherwise the task stays queued with a wait that names why per host,
  no run is made and no other host is tried; a handover off B starts no run and the task stops with the reason. A task whose pick would be refused costs no
  pick. A quota fallback to a kind no host takes now is not taken or kept: the task starts once its own quota is back.
- Source: —. Test: `internal/sched` `TestLD33AnEndpointKindStartsOnlyOnItsHost`,
  `TestLD33AKeptTaskNeverMovesToItsEndpoint`, `TestLD33ARunSpecOffItsEndpointHostIsRefused`,
  `TestLD33APickedTaskOffItsEndpointHostCostsNoPick`,
  `TestLD33AnUnhostedQuotaFallbackIsNotKept`, `TestLD33AQuotaFallbackRefusedAfterItsPickIsForgotten`,
  `TestLD33TheSpreadKeepsAKeptTaskOffAnEndpointElsewhere`, `TestLD33AHandoverOffTheEndpointHostGoesToTheOwner`. Mark: CHANGES (new).
