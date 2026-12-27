## Load-aware placement

The load reading of a worker host ([`spec/placement.md`](../spec/placement.md), [ADR-0034](../adr/0034-own-load-probe.md)).
The judge is a pure function: LD-3, LD-4, LD-6, LD-18 and LD-19 state its answers. The scheduler asks a placement for
the host of every start (LD-1), which chooses among the allowed hosts by their charged load, else by their live workers
(LD-12, LD-13, LD-15 to LD-17); `fanind` records what the judge says of the chosen host (LD-9). With `enforce` a start
waits while its host is full (LD-2, LD-4 to LD-8), and the waiting projects take a host's slots in the order of LD-18
and LD-19. What the owner sees of the keeper's answer
(`fanin status`, the Hosts view, the queue chip, the project rank) is in ST-11, ST-12 and UI-38 to UI-41.

**LD-1**
- Given: `placement.load: off`, or no `placement` block.
- Then: no reading gates a start, no `host_load` event is written and nothing is counted; `os` and `arch` of each host are
  kept. A reload to `observe` is in force at the next reading and start. Another value is a load error.
- Every start is asked for its host. For a project with one host the answer is the task's kept host, else the
  project's; admission is unchanged.
- The scheduler asks before the pick and again right before the run is written; the second answer binds and its start
  is booked in the same step. A task without a host in the answer gets no picker and no run, and the ready task behind
  it starts in the same pass: in `fill`, the fix lane, start now and the lane of a paused project. An answer that cannot
  be given and names no host fails the step, naming the task and the project; beside a host it is logged and the start
  proceeds.
- Source: —. Test: `internal/sched` `TestLD1OffAnswersTheProjectsHost`, `TestPlacementIsAskedBeforeAndAfterThePick`, `TestATaskWithoutAHostLetsTheNextOneStart`, `TestPlacementClass`, `TestPlacementErrors`, `TestTheRunStartsOnTheAnswersHost`; `internal/config` `TestLD1PlacementLoadKey`; `cmd/fanind` `TestLD1OffWatchesNothing`. Mark: CHANGES (new).

**LD-2**
- Given: `enforce`, host A reads load 1.2 per core, a ready ordinary task of a project on host A.
- Then: no picker and no run starts and the task stays queued; its wait kind is `host_full` (`queue_waiting` carries it,
  SF-31), and `fanin why` names host A, the measure, the value and the limit: `task t12 waits: host A is full (load 1.2
  per core, limit 1.0). It starts when host A has room.` A task of a normal project behind top-ranked ones is told
  `2 tasks of top-ranked projects start before it.` instead. No stalled-loop question is raised (WD-13). After two
  readings at 0.6 the task starts on the next pass. No mode of `placement.load` warns at `config validate`.
- A keeper that cannot answer, also one that cannot count the live workers, names no host: the step fails, the error is
  logged, and a later pass starts the task. A wait the store refuses to record fails the step and starts nothing.
- Source: concept load-placement. Test: `internal/sched` `TestLD2EnforceHoldsAStartWhileTheHostIsFull`,
  `TestLD2TheWaitSaysWhy`, `TestLD2AFailingWatchStartsNothing`, `TestLD2AnUnrecordableWaitStartsNothing`; `cmd/fanind` `TestLD2EnforceNamesNoHost`, `TestLD2AnUnreadableStoreHoldsTheStart`;
  `internal/api` `TestWhyOf`; `internal/config` `TestLD2NoPlacementModeWarns`. Mark: CHANGES (new).

**LD-3**
- Given: host A is full at load 1.2 per core, then reads 0.9, 0.6, 0.9, 0.6, 0.6.
- Then: it stays full until the last (fifth) of these readings; exactly one change to full and one to room, each with one
  `host_load` event and none between. Memory,
  disk and swap have their own two limits. A reading given twice, a gap of more than 90 s or a missing field breaks
  the row.
- Source: —. Test: `internal/hostload` `TestLD3OneChangeToFullAndOneToRoom`, `TestLD3ReadingsOutOfRowDoNotCount`, `TestLD3EachMeasureHasItsTwoLimits`, `TestLD3SwapNeedsTwoReadingsEachWay`; `cmd/fanind` `TestLD3OneEventPerChange`. Mark: CHANGES (new).

**LD-4**
- Given: an idle 16-core host with enough memory and 10 ordinary starts asked for in one pass.
- Then: 7 are allowed and the 8th is refused at a charged load of 1.0; 3 min later, with an idle reading, the rest are
  allowed. A host with 8 GiB available takes one ordinary start; one with less, or with 2 cores, only a priority start.
  Among several hosts with room the lowest charged load wins, within 0.1 the fewest live workers, then the list order.
- With `enforce`, 10 ready tasks in three projects on that host: 7 start in the first pass and 3 wait with `host_full`;
  3 min later, with an idle reading, the rest start. The first to start is the fix-lane task, then the tasks of the
  top-ranked project, then the others by longest waiting, whatever the order of the project files. A start that waits
  for its picker is charged like a booked one, so the last room goes to one pick.
- Source: —. Test: `internal/hostload` `TestLD4AnIdleHostTakesSevenStartsThenWaits`, `TestLD4TheChargeCountsMemory`, `TestLD4AReadingIsJudgedWithTheChargeOfItsStarts`, `TestLD4TheTieBreakAmongHostsWithRoom`; `internal/sched` `TestLD4AnIdleHostServesTheWaitersInOrder`, `TestLD4AStartInItsPickIsCharged`; `cmd/fanind` `TestLD4ThePickIsCharged`. Mark: CHANGES (new).

**LD-5**
- A probe answer without `memory_available`, or whose `load` is not the JSON reading, gives a reading that reports the
  field as absent, never zero; the host's state does not change. A host of an older `fanin` stays `up` without a load and
  gets no `--disk`; an upgraded one gets it on the next probe; a failed probe forgets the last answer.
- A host without a reading, with one older than 90 s, with 0 cores, without a judged field or with a `swap_out` counter
  that went backwards is `unknown` with a reason, never `room`: an ordinary start is held, a priority start passes once
  per settling time, but not past `max_workers`.
- With `enforce` no ordinary task starts on an `unknown` host, and `fanin why` names the reading: `host A has given no
  load reading for 2 min`, or the missing field with the age of the reading.
- Source: —. Test: `internal/sched` `TestLD5AnUnknownHostHoldsAnOrdinaryStart`; `cmd/fanind` `TestLD5TheWaitNamesTheReadingAndItsAge`; `internal/hostload` `TestLD5ReadingWithoutMemoryAvailable`, `TestLD5ALoadThatIsNotTheReadingGivesNoFields`, `TestLD5AReadingSurvivesTheWire`, `TestLD5AHostWithoutAFullReadingIsUnknown`, `TestLD5AStaleOrMissingReadingIsUnknown`, `TestLD5AnUnreadMeasureKeepsItsHysteresis`, `TestLD5TheTightestDiskDecides`; `internal/hosthealth` `TestLD5AnOlderHostStaysUpAndIsNeverAskedForDisks`, `TestLD5AnUpgradedHostIsAskedForDisksOnTheNextProbe`, `TestLD5AFailedProbeForgetsTheLastAnswer`, `TestLD5AnUnreadableLoadIsLoggedAndChangesNoState`, `TestLD5NoLoadOfAHostThatIsNotProbed`; `cmd/fanind` `TestLD5EveryListedHostIsAskedForItsProjectsDisks`; `pkg/faninmcp` `TestLD5RH43RaisedTheProtocolOnly`. Mark: CHANGES (new).

**LD-6**
- Given: host A soft-full by its load.
- Then: a priority start passes once per settling time (3 min), an ordinary start never. At `max_workers`, below the
  disk limit, below 5 % memory or at critical pressure neither starts; start now passes `max_workers` only.
  A hard limit that one disk path, the memory or the macOS pressure reaches holds also when another of them is missing.
- With `enforce`, a fix-lane task, a `high` task and an ordinary task, all ready in three projects, on a soft-full host
  A: the fix-lane task starts, the `high` task starts once the settling time has passed, the ordinary task waits. With
  host A at `max_workers` or below the disk limit, none of the three starts.
- With `enforce` and two allowed hosts, host A below the disk limit at load 0.1 and host B soft-full at load 1.2: an
  ordinary start is chosen for host A and waits, a priority or start now start is chosen for host B and passes.
- A priority start goes to the admitting host of lowest charged load: host A soft-full at load 1.2 before host B
  without a reading, which is chosen only when no admitting host has one. A priority start that waits for its picker
  on host A holds A's pass, so the next priority start is chosen for host B.
- Source: —. Test: `internal/hostload` `TestLD6PriorityPassesASoftFullHostOncePerSettlingTime`, `TestLD6AStartOnAHostWithRoomUsesNoPass`, `TestLD6NothingPassesAHardLimit`, `TestLD6AMissingInputHidesNoHardLimit`, `TestLD6TheVerdictNamesTheMeasuresInOrder`, `TestLD6StartNowSharesTheOnePass`, `TestLD6AnUnknownClassIsHeldLikeAnOrdinaryOne`; `internal/sched` `TestLD6PassesOfAFullHost`, `TestLD6TheSpreadAsksWithTheClass`; `internal/hostload` `TestLD6TheChoiceOfAPassRanksByLoad`; `cmd/fanind` `TestLD6TheChoiceTakesAHostThatAdmitsTheClass`, `TestLD6AWaitingPickHoldsItsPass`. Mark: CHANGES (new).

**LD-7**
- Given: `enforce`, host A full, a live task there.
- Then: a handover's fresh run starts on host A, past every limit of the host: it replaces a worker and is not asked
  for its host. A nudge to a live worker (a fix round, a stall) starts nothing and is never held.
- Source: concept load-placement. Test: `internal/sched` `TestLD7AHandoverIsNotHeld`. Mark: CHANGES (new).

**LD-8**
- Given: `enforce`, host A full for 30 min on the manual clock with two tasks waiting.
- Then: one owner note names host A, the measure and the two tasks; a note that cannot be sent is tried again on the
  next tick and never sent twice; a second note follows only after the host had room in between. `observe` and a
  full host that holds no task send none. A host without a usable reading is named so, not as full, and one waiting
  task reads `1 task waits`.
- Source: concept load-placement. Test: `cmd/fanind` `TestLD8OneNoteForAHostThatStaysFull`, `TestLD8NoNoteWithoutAHold`, `TestLD8TheNoteText`.
  Mark: CHANGES (new).

**LD-9**
- Given: `observe` or `enforce`, host A over a soft limit.
- Then: in `observe` the task starts; one `host_load` event with the detail `would_hold` and `fanin_host_would_hold_total`
  record that it would have been held, however often it was asked for before. `enforce` holds it (LD-2).
- A host that sends no load is `unknown` with the reason `no load reading`; one that stops answering becomes `unknown`
  after 90 s. An event that cannot be written is tried again after the next reading. When the live workers cannot be
  read the start proceeds and the error names the host. `max_workers` and `local_max_workers` are at least 1, default to
  the sum of `max_parallel` of the host's projects and are live. `local` is read in process.
- Source: —. Test: `cmd/fanind` `TestLD9ObserveRecordsTheWouldHold`, `TestLD9RoomAndUnknown`, `TestLD9AFailedEventIsTriedAgain`, `TestLD9ProbeWithoutALoad`, `TestLD9ASilentHostGoesStale`, `TestLD9KeeperWithoutAnAnswer`, `TestLD9StartsAreCharged`, `TestLD9PriorityPassIsNoWouldHold`, `TestLD9WorkersCountByTheHostOfTheRun`, `TestLD9LocalIsReadInProcess`, `TestLD9AnUnusedHostWritesNoEvent`, `TestLD9TheMonitorFeedsTheKeeper`; `internal/config` `TestLD9MaxWorkersOfAHost`, `TestLD9PlacementKeysAreLive`, `TestLD9MaxWorkersIsAtLeastOne`; `internal/hosthealth` `TestLD9EveryProbeTellsItsLoad`; `internal/metrics` `TestLD9HostMetrics`; `internal/model` `TestLD9HostLoadAttrs`; `internal/sched` `TestLD9TheLoadKeeperWatchesTheChosenHost`, `TestLD9TheLoadKeeperWatchesTheSpread`. Mark: CHANGES (new).

**LD-10**
- Given: `fanind` restarts while host A is full and two runs there are 1 min old.
- Then: host A is `unknown` until its first reading, and that reading is judged with both runs as unsettled starts. A
  remote host takes no start of any class until its first probe says `up` (RH-31).
- Source: —. Test: `cmd/fanind` `TestLD10Restart`; `internal/store` `TestLD10HostRuns`. Mark: CHANGES (new).

**LD-11**
- Linux and macOS fixtures of the reader's sources parse to the same fields; a missing or unreadable source leaves its
  field absent, never zero. A disk path that does not exist yet is measured at its nearest existing parent.
  macOS pressure `warn` makes the host full (soft), `critical` hard.
- Source: —. Test: `internal/hostload` `TestLD11LinuxAndMacOSParseToTheSameFields`, `TestLD11MissingLinuxSourceLeavesItsFieldAbsent`, `TestLD11MissingMacOSSourceLeavesItsFieldAbsent`, `TestLD11DiskOfAPathNotThereYetIsItsNearestParents`, `TestLD11MacOSPressureMakesTheHostFull`; `cmd/fanin` `TestLD11HostProbeGolden`, `TestLD11HostProbeWithADiskThatCannotBeMeasured`. Mark: CHANGES (new).

The host a task keeps ([`spec/kept-host.md`](../spec/kept-host.md)), hosts, labels and needs
([`spec/placement.md`](../spec/placement.md)) and the doctor rows of a listed host
([`spec/remote-hosts.md`](../spec/remote-hosts.md#doctor-rh-29)) and the choice of a new task's host
([`spec/placement.md`](../spec/placement.md#the-choice)).

**LD-12**
- Given: a project with `hosts: [a, b]`, both up, no load judge; two ready tasks.
- Then: the first starts on A, the second on B, each with its worktree and run files over its own host's runner, and
  the task and the run store the host. A start that waits for its picker counts on its host, so two starts of one
  pass take two hosts. `local` in the list is a host like the others. A later run of a task stays on its host.
- With A not `up` every new task starts on B and the project is not held; the tasks kept on A wait.
- Every listed host is wired: a listed host without a runner fails the start, naming the project and the host; the
  temp sweep covers every listed host; the capacity of each listed host counts the project's `max_parallel`, and
  the placement list has one entry per host.
- A project with one host behaves as before (LD-1).
- With a load judge, A full and B with room: the task starts on B; its worktree steps and worker use B's runner, the
  task and the run store B. The judge is asked for the allowed hosts only.
- Every listed host gets its tunnel, probe, run-file host and scheduler entry.
- Source: concept load-placement. Test: `internal/sched` `TestLD12TheLoadChoosesAmongTheAllowedHosts`, `TestLD12TwoTasksOfOneProjectRunOnTwoHosts`,
  `TestLD12OneHostDownNeverStopsTheProject`, `TestLD12EveryListedHostMustBeWired`,
  `TestLD12TheTempSweepListsEveryListedHost`; `cmd/fanind` `TestCapacityOfAProjectOnSeveralHosts`,
  `TestPlacement`, `TestLD12EveryListedHostIsWired`. Mark: CHANGES (new).

**LD-13**
- Given: hosts A and B with live workers; then A with 8 cores and B with 4.
- Then: the new task goes to the host with the fewer live workers, on a tie to the first of the list. With the cores
  of both known the workers count per core (2 on A against 1 on B is a tie, 2 against 2 goes to A); with the cores of
  one unknown the plain count decides. The cores of the control host are its own count, those of a worker host its
  reading's.
- With readings the charged load per core decides: 0.3 and 0.3 goes to A, 0.3 and 0.6 to A, 0.6 and 0.3 to B; 0.3 with
  a worker against 0.35 without goes to B. A start in its pick is charged.
- The answer names every host: the chosen one without a reason, the others with `not_best` and both counts,
  `kept_elsewhere`, `not_up`, `no_mirror` or `worker_kind` (a task whose next run is `opencode`, also by quota
  fallback, stays on the control host). A live count that cannot be read is an error, never zero.
- Source: concept load-placement. Test: `internal/sched` `TestLD13LeastLoaded`,
  `TestLD13TheSpreadWeighsTheWorkersByTheCores`, `TestLD13TheAnswerNamesEveryHost`,
  `TestLD13AQuotaFallbackToOpencodeStaysOnTheControlHost`; `cmd/fanind` `TestHostCores`, `TestSchedDepsWireTheSpread`,
  `TestLD13ChooseByLoad`.
  Mark: CHANGES (new).

**LD-17**
- Given: a project with `hosts: [a, b]`, no load judge; A is down and B has no mirror; then both down; then both
  not probed yet.
- Then: the task stays queued without a picker call or a run row, `fanin why` names the reason of each host, and it
  starts once a host is allowed again. With no host up the project is held as a one-host project is (RH-5); a host
  whose health is unknown is not up. A mirror that is missing names its `git clone --bare`; one that cannot be read
  is an error text of its own, never "present". Without the mirror of the project's first host no host takes a
  task, the control host included. A project without tasks is held by the same rule.
- The wait is of kind `host` when a host that is not up is a cause, else `host_full`, and `fanin why` says per host what
  it lacks, or that the worktree of a started task is there. The short reason of a started task names its own host only.
  It raises no stalled loop.
- With `observe` and every host up but full the task starts on the one with the lowest charged load and the would-hold
  is recorded. A host without a reading comes after those with one. With `off` or no reading at all the live workers
  decide. A count that cannot be read is an error and no host.
- Source: concept load-placement. Test: `internal/sched` `TestLD17NoHostUpHoldsTheProject`,
  `TestLD17NoHostAllowedKeepsTheTaskQueued`, `TestLD17TheFirstHostsMirrorIsNeededForEveryHost`,
  `TestLD17ATaskNoHostTakesSpendsNoPicker`, `TestLD12AProjectWithoutTasksIsHeldOnlyWithNoHostUp`,
  `TestLD17HostWaitText`, `TestLD17TheShortReasonOfAKeptTaskNamesOnlyRealReasons`,
  `TestLD17ProjectWhoseTasksWaitForHostsIsNotStalled`; `cmd/fanind` `TestHostMirror`,
  `TestLD17ChooseWithoutRoom`; `internal/hostload` `TestLD17VerdictWords`, `TestLD17LeastLoaded`; `internal/model`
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
- Migrating a store with running tasks fills the host from the newest run. A task left without one, with a worktree or
  local branch still open, keeps the host of its newest run that launched, `local` for the control host; a run that
  never launched proves no host. A task whose rows are released, or without a launched run, stays free.
- Source: concept load-placement. Test: `internal/store/task_host_test.go`, `internal/sched/task_host_test.go`,
  `internal/sched` `TestLD14AStartedTaskWaitsForItsHost`, `TestLD14AHostThatCannotBeStoredGetsNoWorktree`, `TestScopeCompanionReadsSC38`, `internal/verify` `TestVerifyRunsOnTheTasksHost`,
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
  judged by the reading; a worker host without one is not allowed yet, and its first reading wakes the scheduler. The
  platform of the control host is known from the start of `fanind`. The one host of a project is judged too.
- Source: —. Test: `internal/config` `TestLD15HostsList`, `TestLD15Needs`, `TestLD15ReloadClasses`; `internal/sched`
  `TestLD15OnlyAHostWithEveryNeededLabelTakesTheTask`, `TestLD15ATaskNoHostSuitsIsSkipped`; `cmd/fanind`
  `TestLD15TheFirstPlatformWakesTheScheduler`. Mark: CHANGES (new).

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

The order in which projects that wait for one host are served ([`spec/placement.md`](../spec/placement.md#order-of-the-waiters)).

**LD-18**
- Given: waiting for host A: a `low` task of project P (rank `top`, 1 min), a `high` task of Q (rank `normal`, 10 min)
  and a task of R (rank `normal`, 5 min); then a fix-lane task of R as well.
- Then: the order is P, Q, R; with the fix-lane task R's fix, P, Q. A project without `rank` is `normal`. Any other
  value than `top` or `normal` fails the config load, naming the project's file, the value and the allowed ones. A
  changed `rank` is live on reload.
- With `enforce` the tasks start in that order on host A's free slots, and a waiting task of a normal project is told how
  many tasks of top-ranked projects start before it.
- A project offers only a task its fill can start now: with its fix lane busy, a queued fix task of a normal project
  does not put that project in the fix-lane tier, so a top-ranked task takes the free slot before its ordinary task.
  The same holds for a fix task no host takes (a label no host has).
- Source: —. Test: `internal/sched` `TestLD4AnIdleHostServesTheWaitersInOrder`, `TestLD2TheWaitSaysWhy`, `TestLD18AnOfferIsATaskTheFillCanStart`, `TestLD18AFixTaskWithoutAHostIsNoOffer`; `cmd/fanind` `TestLD18TheWaitCountsTheTopTasksAhead`; `internal/hostload` `TestLD18LD19OrderOfOffers`; `internal/config` `TestLD18ProjectRank`,
  `TestLD18RankIsLive`. Mark: CHANGES (new).

**LD-19**
- Given: two projects P1 and P2 of rank `top` and a project Q of rank `normal`; P1 picks a `high` task waiting 1 min
  before a `normal` one waiting 9 min, P2 has a task waiting 5 min; then neither top project has an offer.
- Then: P2's task goes first, then P1's `high` task, then Q's; without a top offer Q's task goes first.
- With `enforce` and the top project at its `max_parallel`, Q's task takes the free slot at once and a waiting top task
  waits with `slots_busy`, not for the host.
- Source: —. Test: `internal/hostload` `TestLD18LD19OrderOfOffers`; `internal/sched` `TestLD19ANormalProjectTakesTheSlotNoTopTaskCanUse`. Mark: CHANGES (new).

**LD-21**
- Given: a project with two hosts in its list, one of which has a `host_paths` entry with its own clone and worktree
  dir.
- Then: a task works below the paths of its host, a host without an entry below the project's own. What fanind reads for
  itself, `instructions_file` included, takes the entry of `local`, else the project's own. An entry of a host that is not listed, a relative path and
  a clone another project has on another host are refused; a change of an entry needs a restart. On one host an entry
  gives no two projects the same clone, a clone or worktree dir inside the other's clone, or the same worktree names; a
  shared worktree dir with two clone names loads, and so does every pair without `host_paths` that loaded before.
- Source: —. Test: `internal/config` `TestLD21HostPaths`, `TestLD21NoTwoProjectsShareTheDirsOfAHost`, `internal/sched` `TestLD21EachTaskWorksBelowItsHostsClone`, `TestLD21TheInstructionsFileIsReadInTheControlHostsClone`,
  `cmd/fanind` `TestLD21FanindReadsTheControlHostsClone`. Mark: CHANGES (new).

How long the load must last, and which runs are workers ([`spec/placement.md`](../spec/placement.md#hysteresis)).

**LD-30**
- Given: host A with room reads 1.2, 1.2, 1.2 and 0.9 per core; then 1.2 four times; then 0.9, 0.7, 0.9, 0.7, 0.6.
- Then: the first three readings over 1.0 and the one under keep its room; the fourth of four in a row makes it full,
  with one `host_load` event whose `value` is the newest reading. The verdict names how long: `load 1.3 per core for 2
  min, limit 1.0` (four readings, 90 s, are 2 min; the time follows the one time format of the views). It has room again
  after two readings in a row at or under 0.7, as before. A gap of more than 90 s or a reading without `load1` inside
  the row starts the row again; neither clears a full host. Disk, memory below 5 % and macOS pressure `critical` still
  fill a host with one reading.
- Source: —. Test: `internal/hostload` `TestLD30TheLoadFillsAHostOnlyWhenItLasts`,
  `TestLD30TheVerdictNamesHowLongTheLoadLasted`, `TestLD30TheTimeFollowsTheOneTimeFormat`,
  `TestLD30ARowEndsAtAGapOrAMissingLoad`, `TestLD30AHardLimitNeedsOneReading`; `cmd/fanind`
  `TestLD30OneEventWhenTheLoadLasts`. Mark: CHANGES (new).

**LD-31**
- Given: host A has room after three readings of 1.2 per core; an ordinary start asks for it.
- Then: the start is refused by its charge on the newest reading, `(load1 + 2 x (unsettled + 1)) / cores` at or over
  1.0, although the host's state is room; at 0.9 per core one more start is refused as well.
- Source: —. Test: `internal/hostload` `TestLD31TheChargeOnTheNewestReadingHoldsAStart`. Mark: CHANGES (new).

**LD-32**
- Given: a host with `max_workers` 2 and two live runs whose tasks are gating (or paused, waiting for the owner, after
  their merge); then two working runs as well.
- Then: the host has room for a start, also right after a restart; with the two working runs it is full by workers, 2
  of 2. A live run whose task cannot be read counts as a worker. When the store cannot be read for the workers, the
  error is logged, the reading still counts and no change of state is recorded.
- Source: —. Test: `cmd/fanind` `TestLD32OnlyRunsThatHoldASlotAreWorkers`, `TestLD32ARunWithoutItsTaskIsAWorker`,
  `TestLD32UncountedWorkersRecordNoChange`; `internal/store` `TestLD32AHostRunWithoutItsTask`. Mark: CHANGES (new).

### The idle watch

A host with free places while work that may run there waits ([`spec/placement.md`](../spec/placement.md#the-idle-watch)).
It is recorded in every mode of `placement.load` and starts, asks and changes nothing.

**LD-22**
- Given: host A with `max_workers: 4` and one working run; project P lists A and has two queued tasks that wait for
  task t-1, which is running.
- Then: after 15 minutes of ticks with free places and waiting work, one `host_idle` event with `host_idle_state: idle`,
  `free: 3`, `waiting: 2`, `kind: predecessor`, `task: t-1` and `since` the first such tick; before that none, and later
  ticks write none. The snapshot's `hosts[].idle` and the event's detail carry
  `Host A: 3 of 4 places free for <minutes> min while 2 tasks wait. 2 stand behind t-1, which is running.`;
  `fanin status` prints that line under the host lines, and `fanin_host_idle_places{host="A"}` is 3 (0 before). A host
  that is not idle has no `idle` key and no line.
- Source: —. Test: `internal/hostload` `TestLD22IdleNamesTheKey`, `TestLD22IdleSentence`; `internal/model`
  `TestLD22HostIdleAttrs`, `TestLD22RootClause`; `cmd/fanind` `TestLD22HostIdleAfterFifteenMinutes`; `internal/api`
  `TestLD22SnapshotCarriesTheIdleBlock`; `cmd/fanin` `TestLD22StatusPrintsTheIdleSentence`; `internal/metrics`
  `TestLD22HostIdlePlaces`. Mark: CHANGES (new).

**LD-23**
- Given: projects P and Q list host A; P's first task waits on a paused project, Q's two tasks wait for t-1; then Q
  has one such task, and P's task waits longer.
- Then: the cause is (`predecessor`, t-1) with 2 tasks behind it; on the tie of one task each it is P's
  `project_paused`, whose first task has waited longest; on a tie of that too, the lower task ID. Only a project's first
  task in pick order names a candidate.
- Source: —. Test: `internal/hostload` `TestLD23TheBiggestCauseWins`; `cmd/fanind` `TestLD23TwoProjectsTheBiggestCause`.
  Mark: CHANGES (new).

**LD-24**
- Given: host A with waiting work that is `full` by load, has no reading, is not up, or has `max_workers` runs that
  hold a slot; then A with room by load, and A full by load with `placement.load: off`. Separately: A idle, then a
  drain or a deploy drain that holds every start; and a drain that cannot be read.
- Then: the first four have no free places and never get a `host_idle`; A with room does, and with `off` the load is
  not read, so the full host is idle too. A drain ends the stretch with one `busy` event and A stays not idle while it
  holds; an unreadable drain logs the error and keeps the last state.
- Source: —. Test: `internal/hostload` `TestLD24NoFreePlacesNoIdle`; `cmd/fanind` `TestLD24NoPlaceNoIdle`,
  `TestLD24ADrainHoldsTheStarts`. Mark: CHANGES (new).

**LD-25**
- Given: on host A one working run, one of a gating task and one of a task that waits for the owner; two working runs
  stored without a host; this host has `local_max_workers: 2` and a queued task.
- Then: A has 3 free places; the runs without a host count on this host, which has none free and is not idle.
  `store.HostRuns` marks a run whose task gates, merges, is parked or waits for the owner as holding no slot.
- Source: —. Test: `internal/store` `TestLD25HostRunsHoldSlot`; `cmd/fanind` `TestLD25WaitingRunsHoldNoPlace`. Mark:
  CHANGES (new).

**LD-26**
- Given: host A with free places and one queued task that may not run there: of a project that does not list A, with
  a label A lacks, kept on another host, continuing a branch whose open worktree is on another host of its project, or
  of a project whose host_check has not passed on A; a backlog task.
- Then: A is not idle; the task whose worktree is on this host is this host's work. `sched.Deps.Unfit` refuses a host
  for a task kept elsewhere, an `opencode` worker on a remote host, a missing label and a host_check that has not
  passed, and allows the rest.
- Source: —. Test: `internal/sched` `TestLD26UnfitFiltersAHost`; `cmd/fanind` `TestLD26OnlyAllowedWorkCounts`,
  `TestLD26AWorktreeKeepsTheBranch`. Mark: CHANGES (new).

**LD-27**
- Given: host A idle behind t-1; then its first task waits for t-5; two ticks that change nothing; then runs that fill
  its last place. Separately: A idle, then a reload after which no `loop: fanin` project lists A, with the first
  write failing; and A idle, its `busy` event unwritable until a new stretch has lasted 15 minutes.
- Then: one more `idle` event naming t-5, no event for the two ticks, and one `busy` event with the numbers of its tick
  and the kind and task last recorded; all three carry the same `since`, the positive signal for the ticks between.
  The snapshot and the metric show A as not idle. A host no project lists any more leaves the snapshot and the metric
  on the next tick and gets one `busy` event (`0/0`) on the first tick that can write it; then the watch forgets it.
  The new stretch gets its own `idle` event with its own `since`.
- Source: —. Test: `cmd/fanind` `TestLD27OneEventPerChange`, `TestLD27AHostLeavesTheWatch`,
  `TestLD27ANewStretchAfterAnUnwrittenBusy`. Mark: CHANGES (new).

**LD-28**
- Given: host A with free places and one queued task without a published wait.
- Then: after 15 minutes the `host_idle` has `kind: ready`, the sentence ends `nothing holds them, yet none starts`,
  and a WARN line names the `task_id`.
- Source: —. Test: `internal/hostload` `TestLD28NoWaitIsReady`; `cmd/fanind` `TestLD28ReadyIsAWarning`. Mark: CHANGES
  (new).

**LD-29**
- Given: host A idle; then the published queues cannot be read, a project that lists A has no published queue, the
  live runs cannot be read; then all can be read and A has no waiting work. Separately: the idle event cannot be
  written; and fanind restarts 10 minutes into a stretch.
- Then: each unreadable tick logs the error with the host and A stays idle; the readable tick writes one `busy`. An
  unwritable event is written on the next tick with the `since` of the stretch. After the restart the count starts
  again: no event 10 minutes later, one 16 minutes later. Without the scheduler's queues the watch is off.
- Source: —. Test: `cmd/fanind` `TestLD29FailClosed`. Mark: CHANGES (new).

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

**LD-34**
- Given: an endpoint kind with `max_sessions: 2` and three ready tasks; then one run ends; then fanind restarts, also
  with another worker kind of the project. Separately: `max_sessions` unset; a reported run; a start now task; a quota
  fallback to the full endpoint; a count that cannot be read; kinds without an endpoint.
- Then: exactly two spawns, and the third task waits (`host_full`) with the sessions in use and the limit; it starts when
  a stop is recorded. The restart keeps the count, by the kind each run started with. Unset is 1. A reported run keeps
  its session, start now waits, the fallback is not taken, no parked fix is pulled from the backlog, an unreadable count starts nothing. Without an endpoint
  nothing is counted.
- Source: owner task fanin-1880. Test: `internal/sched` `TestLD34AnEndpointTakesMaxSessionsRuns`,
  `TestLD34ARestartKeepsTheCount`, `TestLD34AFullEndpointTakesNoQuotaFallback`,
  `TestLD34AnUnreadableCountStartsNothing`, `TestLD34WithoutAnEndpointNothingIsCounted`,
  `TestLD34TheWaitNamesWhatEndsIt`; `internal/store` `TestLD34LiveRuns`. Mark: CHANGES (new).

**LD-35**
- Given: two projects on two kinds that name the same server, spelled differently, with caps 1 and 2.
- Then: the runs of both count together, and each kind starts only below its own cap. A loopback server of another
  host, another port, path or server is another endpoint.
- Source: owner task fanin-1880. Test: `internal/sched` `TestLD35TheCapHoldsAcrossProjectsAndKinds`; `internal/config`
  `TestEndpointServerLD35`. Mark: CHANGES (new).

**LD-36**
- Given: a full endpoint with cap 1; a handover of the run on it; a handover of a run whose kind became the endpoint's.
- Then: the first fresh run starts at once in the session of the spent one. The second handover waits, the spent run
  stays live, and the fresh run starts when the session is free.
- Source: owner task fanin-1880. Test: `internal/sched` `TestLD36AHandoverAndTheCap`. Mark: CHANGES (new).

**LD-37**
- Given: a picker, a planner and a triage of an endpoint kind with cap 1.
- Then: each holds a session while it runs, a pick and its run one together. On a full endpoint the picker and the
  planner are not called and the task waits; an answered plan goes on; a triage is not called and counts as failed.
- Source: owner task fanin-1880. Test: `internal/sched` `TestLD37PickersHoldASession`, `TestLD37TriageHoldsASession`.
  Mark: CHANGES (new).

**LD-38**
- `endpoint.max_sessions` is a whole number of at least 1; unset is 1, anything else refuses the config.
- Source: owner task fanin-1880. Test: `internal/config/endpointsessions_test.go`. Mark: CHANGES (new key).
