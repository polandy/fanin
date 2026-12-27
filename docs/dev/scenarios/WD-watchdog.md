## Watchdog

These scenarios cover how a hung loop is detected and killed.

**WD-1**
- A loop is hung when it holds its lock, its newest event (or gate beat) is ≥ 45 min old, and the worker is
  idle, done or gone.
- Then: kill the loop's process subtree (found through the lock's `/proc` fd openers), write the `.watchdog`
  mark, and log `watchdog: … hung`.
- Source: `watchdog.sh`. Test: `internal/sched/timers_test.go`, `internal/sched/faults_test.go`, `internal/sched/timer_test.go`. Mark: CHANGES (C-LOCK).
  fanin has no loop processes. A run without a heartbeat or result for `worker_timeout` is ended by the timer.
  fanin itself is supervised by systemd.

**WD-2**
- Spared:
  - No lock or a dead holder.
  - A working or blocked worker.
  - A merge lock held by the loop.
  - A worker's own bg footer, up to 180 min.
- Source: `watchdog.sh`. Test: `internal/sched/timer_test.go`. Mark: PARITY (as run-timeout exceptions).

**WD-3**
- Given: an unreadable worker status (no jq) or a corrupt event date.
- Then: the watchdog dies loudly or reports the lane unreadable. It never kills.
- Source: `watchdog.sh`. Test: `internal/sched/branch_faults_test.go`, `internal/sched/faults_test.go`, `internal/sched/timer_test.go`. Mark: PARITY (fail closed: an unknown state never ends a
  run).

**WD-4**
- It works when started by systemd with a bare environment.
- Test: `cmd/fanind/bare_env_test.go`. Mark: PARITY (fanin's unit, `deploy/systemd/fanind.service`).

**WD-5**
- Given: a run that is still working `worker_max_wall` (90 min) after its start.
- Then: it is handed over to a fresh run with `wall time spent: …`, or its task pauses after `max_runs_per_task`
  runs. A dialog, a held lock, own background work or an unknown status still spares it. A run whose task waits for
  the owner only ends (WD-40).
- Source: none; the bash watchdog has no wall limit. Mark: CHANGES (C-BUDGET).

**WD-6**
- Given: a run that reported `done_pr #n` and was nudged back to working (a fix or review nudge) times out.
- Then: the PR is gated again as if the run had just reported it; the task neither fails nor pauses. A task that
  waits for the owner is WD-40.
- Source: incident 2026-11-29. Test: `internal/sched/wall_test.go`. Mark: CHANGES.

**WD-7**
- Given: a run without a result times out (`worker_timeout`).
- Then: while the task has used fewer than `max_runs_per_task` runs, the run is handed over to a fresh one with
  `worker timeout: no heartbeat or result for <d>`. Only the last run's timeout fails the task, and then the
  owner gets the stuck question (OA-13). A task that waits for the owner is WD-40.
- Source: incident 2026-11-29. Test: `internal/sched/wall_test.go`. Mark: CHANGES (C-BUDGET).

**WD-8**
- Given: a non-terminal task with no driver in the store: no observed run, no armed timer, no open owner question,
  no hold and no dependency on a non-terminal task.
- Then: a reconciliation pass at the start and every 60 s repairs it from stored state and records `reconciled`
  with the reason. A live run nobody observes is observed again. A working run without its stall or timeout timer
  gets it armed. A gating task without a gate read gets one at once, also when its latest run has no result. A stopped task without a question gets the
  stuck question. A timer or question the task no longer needs is closed. A gating task whose ready verdict waits
  for the go is left alone. The pass is plain Go over store rows: no LLM call, no nudge. A pass that is due while store events are unread waits for them, at most `ReconcileMaxDefer` (3 × 60 s); then it runs on rows read again after the events the step already handled, with the same guards (busy turns, leases, armed timers), and logs `sched: reconcile ran after deferral` with the deferred duration; `fanin_reconcile_deferrals_total` counts each deferral. An unreadable store is a
  failed step, repairs nothing, and is retried. The scheduler test harness checks the same invariant after every
  settled step and fails the test when a non-terminal task has no driver, a running task holds a slot without a
  run, or an open question names no open task. It also fails with `timer <kind> fired without progress` when a
  fired timer leaves no event other than `reconciled`, no task state change, no lease start and no question. The
  exceptions are explicit: a stall or worker-timeout timer that only re-arms logs `stall spared` or
  `worker timeout spared`; a timer whose handler failed again logs, for that very timer,
  `sched: timer failed, tried again later` (WD-41); a timer of an ended run or lifted hold only disarms; an await timer;
  a ci hold timer that starts a base read; a gate timer while a read or the task's own merge is in flight. The loop arms its wake
  at the absolute due time, so a pass, retry or hold falls due even when the clock moves while the loop arms it.
  The harness's `until` fails with the test's name and the loop's state at its latest wait after a bounded number
  of steps, or at once when the loop parks on a wake armed after work that was already due. Its `settle` never
  waits for a step nobody owes: when no counted background work, harness post, reap request or runtime event a test
  fed (counted until the loop applied it) is on its way, it posts a wake. While one is, it blocks until one ends or the loop waits again (each posts a harness signal); it never yields in a loop. The loop withdraws that wake at its next
  wait, before it hands the wait over, so a wake the driver posts after it took a wait outlives that handoff and
  steps only a parked loop; between that withdraw and the handoff `settle` posts none. When another reader took the wait its wake was withdrawn at (the loop signals each
  withdrawn wake once it handed that wait over), `settle` posts a fresh wake.
  The harness's `quiet` returns once a wait shows its marker read, which can be before the loop handed that wait
  over; the next `settle` or `until` takes it, so a test that holds the loop at a handoff keys on the step that ran
  its own post and takes every wait up to it, never on a wait number counted after `quiet`.
  Every runtime event a test feeds goes through `feedEvent`; an uncounted one drives the in-flight count below
  zero, and `settle` then fails at once instead of never waking the loop again. `until` (and `onLoopUntil`, `quiet`) fails with the same message once 100 steps in a
  row that it had to wake wrote nothing and started nothing: the loop parked with nothing due. Its `quiet` fails
  the same way at once while a failed step holds the loop or a project past the test clock's now: no step reads the
  marker until the test moves the clock. A ledger the test books into a running loop is written on the loop, so no
  step dispatches a half-booked task.
- Source: —; the wake: the WD-25 hang on PR #368; the woken step: the CH-8 hang on PR #966. Test:
  `internal/sched/timers_test.go`, `internal/sched/progress_test.go`,
  `internal/sched/invariant_test.go`, `internal/sched/wake_test.go`, `internal/clock/clock_test.go`. Mark: NEW.

**WD-9**
- Given: a gate read, review, pre-go check, pick, plan run or merge that never returns.
- Then: it holds a store lease that expires after its own limit plus 10 min. The reconciliation pass ends the
  expired lease with `reconciled` (`activity lease expired: <kind>`) and cancels the activity. Then a gate read
  reads again, a review counts as failed and runs again, a pre-go check or merge asks the owner and never merges,
  a pick spawns without a hint, and a plan task fails. A result that returns after its lease ended is dropped. An
  unwritable lease starts nothing and is retried. An expiry the store cannot record reports nothing until it can.
  A restart drops the leases of the process before it. There is no LLM call.
- Source: —. Test: `internal/sched/reconciler_test.go`, `internal/sched/gate_control_test.go`, `internal/sched/merge_queue_test.go`, `internal/sched/lease_test.go`, `internal/store/lease_test.go`. Mark: NEW.

**WD-10**
- Given: a worker whose run fanind timed out or handed over reports a result with its own run token, and its task
  is neither done nor canceled (WD-24).
- Then: the report is kept as a late result of that run (`late_result`), not refused and not taken as a current
  report. The reconciliation pass adopts it when the task has no newer result: a late `done_pr` becomes the live
  current run's result and the PR is gated, a late `pushed` branch is offered to the current run (`nudge-late`);
  a late result with a newer result on the task is dropped. A wrong token is still refused (401), and so is a
  report of a run that failed, was canceled or succeeded (409). The decision is plain Go: no LLM call.
- Source: —. Test: `internal/report/report_test.go`, `internal/sched/late_result_test.go`. Mark: NEW.

**WD-11**
- Given: a worker whose status cannot be read: its observation cannot start, ends without the agent being gone, or
  the runtime is unreachable.
- Then: the scheduler observes it again with a capped backoff (10 s, doubling up to 5 min) until it reads again; the
  run keeps its slot and is never ended on the unreadable status. Once the status has stayed unknown for
  `unknown_status_limit` (default 30 min) the owner gets one question that names the task and its slot and its task
  waits as `needs_owner`; it asks again only after the status was read once more and lost again. A status that
  recovers before the limit asks nothing. A stopped observation (replaced, its run no longer watched, or its host
  down) posts nothing more to the loop, so it wakes no step.
- Source: —. Test: `internal/sched/observe_test.go`. Mark: NEW.

**WD-12**
- Given: fanind runs under a service-manager watchdog (`NOTIFY_SOCKET`, `WATCHDOG_USEC`).
- Then: the scheduler loop sends `WATCHDOG=1` after each completed iteration and each applied post, at most once per a
  quarter of the interval. A loop blocked in a step or a post sends nothing, so the manager restarts fanind. Without the variables nothing is
  sent; a non-positive or non-numeric `WATCHDOG_USEC` is an error naming the variable; a failed send is returned
  and retried.
- Source: —. Test: `internal/watchdog/watchdog_test.go`, `internal/sched/loopstats_test.go`,
  `internal/sched/post_test.go`. Mark: CHANGES (new).

**WD-13**
- Given: a project with `loop: fanin` and `loop_stall_after` (default 30 min) that has a ready task, no
  worker (no run, picker or planner in a slot) and no event for `loop_stall_after`, for example a pile-up deadlock.
- Then: the loop logs `ready task skipped` with the reason for each ready task (an active PR at
  `max_active_prs`, the parked ceiling, a hold, or "no cause found"),
  logs `project loop stalled`, opens one `stalled` owner question on the oldest ready
  task that names the project, the quiet time, the cause of each task and a recommended action, and counts it in
  `fanin_stalled_projects` and `fanin_stall_alarms_total`. The question moves no task. An event inside the window
  restarts the count; it asks nothing without a ready task; a paused or error-held project is skipped; while the
  question is open it asks no second one; it closes the question once a worker runs or no task is ready. Without an
  owner channel it only logs and counts. When every skipped task waits behind a holder whose task has an open
  owner question, it asks nothing and logs the link to that question (the project's status line names it too);
  an answered "Keep waiting" holds back the next question while the cause is unchanged, a changed cause asks again; the key is in memory, so a restart asks once more.
- Source: —. Test: `internal/sched/timers_test.go`, `internal/sched/stalled_test.go`. Mark: NEW.

**WD-14**
- Given: a project the owner has not stopped, with ready tasks and no busy slot (no run, picker or planner works)
  right after a dispatch pass (stage 2 of the no-deadlock design, owner decision 2026-12-02).
- Then: every skipped ready task has a reason of class `self` (an event inside fanin clears it: the merge of a PR,
  a ci hold lifted by its timer or its fix task, an unpark) or `owner` (only the owner clears it), and the event
  it waits for. A self reason is live when something drives that event: its PR's task is active, the hold's re-read
  timer is armed or its fix task runs, a parked PR's fix runs. An owner reason is live when the project has an open
  owner question. When no ready task is startable and no reason is live, the project is deadlocked: in the same
  step it logs each skip with `reason_class`, `event` and `live`, logs `project deadlocked`, opens one `stalled`
  owner question on the oldest ready task naming each reason, its class and event, and a recommended action, and
  counts it in `fanin_stall_alarms_total`. The open question dedupes (without an owner channel the alarm counts once per deadlock) and closes once a worker runs or no task is
  ready. `loop_stall_after` (WD-13) stays as the backstop. An unreadable store, timer table or question table is an
  error, never a verdict. The board's queued tasks carry `reason_class` (`self` or `owner`) beside `reason`. A
  fixed-seed property test applies random legal events (PRs in every parked state, stop and ci holds, lifts,
  closed PRs, new tasks) and asserts after every settle that a deadlock has its question.
- Source: owner decision 2026-12-02. Test: `internal/model/liveness_test.go`, `internal/sched/liveness_test.go`,
  `internal/api/board_pileup_test.go`. Mark: NEW.

**WD-15**
- Given: a run that reported a result (`done_pr`, `pushed`, `blocked`, `nothing`) reports a further one with its own
  token while the run is `reported` or its task is `gating`, for example two seconds after `done_pr`.
- Then: the first result stands: `run.Result` is unchanged, the further one is kept as one `late_result` event (its
  kind as detail, WD-10) and the worker gets a refusal (409) saying the first result stands. The gate reads the PR
  and starts its review once. The reconciler adopts a late result only of a timed-out or handed-over run and only
  while the task is running, never while it is gating. A further result identical to the first is WD-18. The stop hook refuses a stop only for a run without a
  result, so it cannot trigger the second report. A run sent back to work reports again as before.
- Source: journal (done_pr then blocked on one run overwrote done_pr, the gate never read the PR). Test:
  `internal/report/report_test.go`. Mark: NEW.

**WD-16**
- Given: a repair of the reconciliation pass (WD-8) that has no effect, so the same gap shows again on the same
  task: a live run not observed, a working run without its timers, or a gate wait without a gate read.
- Then: the pass counts the repairs per task and reason. Repair 1 runs at once, repair 2 after 60 s, repair 3
  after a further 2 min. When the gap still stands 4 min after repair 3, there is no 4th repair: `reconcile_loop`
  is recorded, the task moves to `needs_owner` with one stuck question (retry gate when its run reported a PR,
  resume, mark done, cancel) and `fanin_reconcile_loops_total{reason}` counts it (`unwatched`, `no_timers`,
  `no_gate`). Any other event of the task, not the pass's own and not the ones its escalation caused, restarts
  the count. The count is part of the loop state, so a restart keeps it.
- Source: incident (97 repairs of one gate in 97 minutes). Test: `internal/sched/reconciler_test.go`, `internal/sched/reconcile_loop_test.go`.
  Mark: NEW.

**WD-17**
- Given: a run whose result is stored and which has ended, and a path that stores the same result again
  (the timeout gate of WD-6, the opencode delivery, the late adoption of WD-10, a gate re-check).
- Then: the result and the event log stay as they are: exactly one `result_reported` per run result, so the owner
  channel (`fanin wait --owner`) shows each result once. A different result, or a live run (also one the owner sent back with changes), reports as before.
- Source: incident 2026-12-04 (`result_reported … done_pr` four times for a task done for hours). Test:
  `internal/store/tx_test.go`. Mark: NEW.

**WD-18**
- Given: a run whose result is held (the run is `reported` or its task is `gating`) and its worker repeats the same
  result, or one that differs only in whitespace of its text fields.
- Then: the report is normalised and compared with the run's last recorded result; identical is HTTP 200
  `{"status":"unchanged"}` with no event and no state change. A live run sent back to work reports as before.
- Source: arch review E34. Test: `internal/report/unchanged_test.go`, `internal/api/report_routes_test.go`.
  Mark: CHANGES (new).

**WD-19**
- Given: a held run whose worker reports a different result.
- Then: it is handled as WD-15: the first result stands, one `late_result` event, a 409 for the worker.
- Source: arch review E34. Test: `internal/report/unchanged_test.go`. Mark: CHANGES (new).

**WD-20**
- Given: a run that already has a `late_result` event of a kind (a held run's further result, or a result of a timed-out or
  handed-over run) and its worker reports that kind again.
- Then: a unique index on (run, kind) of `late_result` events refuses the second event; the violation is taken as
  already recorded: 200 `unchanged`, nothing written, the first late result kept.
- Source: arch review E34. Test: `internal/report/unchanged_test.go`, `internal/store/tx_test.go`,
  `internal/sched/late_result_test.go`. Mark: CHANGES (new).

**WD-21**
- Given: the store fails while a report is checked against the run's result.
- Then: the worker gets a 5xx, never 200 `unchanged`.
- Source: arch review E34. Test: `internal/report/unchanged_test.go`, `internal/api/report_routes_test.go`.
  Mark: CHANGES (new).

**WD-22**
- Given: a task enters done or canceled (merge, mark done, cancel, cancel with replacement, release) while runs of
  it are still open (starting, working, stalled or reported).
- Then: the same transaction ends every such run `canceled` with the detail `task <state>`; the loop closes the
  worker pane of every run of the task still live, through the same close path a normal run end uses, and logs
  `sched: worker closed` once per closed run.
- Source: fanin-544. Test: `internal/store/tx_test.go`, `internal/sched/reap_test.go`. Mark: NEW.

**WD-23**
- Given: a live worker (its run directory `runs/<run-id>/` has `mcp.json` and no `worker.closed`) whose run is
  terminal or whose task is done or canceled, at fanind start or at a reconciliation pass.
- Then: the reaper ends a still open run `canceled` and closes its worker; a successful close writes
  `worker.closed`, so it is not closed again. A failed close is logged with the run id and retried at the next
  pass; the task's state never waits on it. The active run of a running task is never closed. herdr's `Stop`
  counts a gone agent, or one no longer in the run's pane, as closed; an unknown agent status is an error.
- Source: fanin-544. Test: `internal/sched/reap_test.go`, `internal/runtime/herdr/agent_test.go`. Mark: NEW.

**WD-24**
- Given: a worker of an ended run (timed out or handed over) reports while its task is done or canceled.
- Then: the report is refused with `ErrStaleRun` naming the run (409); no `late_result` is written and the event
  count does not change.
- Source: fanin-544. Test: `internal/report/report_test.go`. Mark: NEW.

**WD-25**
- Given: an open task the reconciliation pass (WD-8) finds with no driver: a running task without a live run (no
  run in a non-terminal state, or the runtime reported its pane gone), a `post_merge` task whose merge is not in
  flight, or a gating task with nothing in flight (no gate read, no merge, no gate timer) after a merge error.
- Then: the same pass drives it, records `reconciled` with the reason and counts it in
  `fanin_reconcile_repairs_total`. A running task's live run whose pane is gone is handed over with rollover
  reason `lost`; a running task whose last run ended is queued again with `task_resumed` and continues with a
  handover; with the run budget spent it goes to the owner as a spent rollover does. A `post_merge` task's PR is
  read: merged, the post-merge path ends as after a recorded merge (hook per the contract, then cleanup); not
  merged, the task gates again on the current head. The gating task gets a gate read on its PR's current head and
  merges on its green, its go still standing. An unreadable PR or store is an error of that pass: logged, no
  state change, not counted, read again on the next pass. Each repair is bounded as in WD-16 (codes `no_run`,
  `post_merge`, `merge_error`): after three, exactly one owner question. A task with its merge, gate read or
  another lease in flight is left alone. The test harness checks after every pass, so also in the random-order
  driver (RP-8), that no open task has one of these gaps unrepaired.
- Source: spec sched-reconcile.md "Bounded repairs" (each case needed the owner). Test: `internal/sched/reconciler_test.go`, `internal/sched/reconcile_driver_test.go`.
  Mark: NEW.

**WD-26**
- Given: the scheduler test harness, whose fakes of every adapter (forge, gate, runtime, worktrees, notifier,
  picker, ...) check the goroutine they run on.
- Then: an adapter call on the loop goroutine fails the test, unless it is one of the known inline calls listed in
  `docs/dev/spec/sched-reactor.md` "Loop goroutine"; each of those is a follow-up to move off the loop.
- Source: owner task fanin-692 (2026-12-07). Test: `internal/sched/loopguard_test.go`. Mark: NEW.

**WD-27**
- Given: a ready fix-lane task that has a lane slot (fewer than `fix_lane_slots` other lane tasks hold one) and is
  not the fix task of a ci hold.
- Then: when a stop hold, a missing physical slot (`max_parallel` plus the lane slots taken) or an unreadable store
  keeps it from starting, `model.Evaluate` reports it in `FixBlocked` at once, with no wait for `loop_stall_after`:
  the task gets one `fix_blocked` event (`reason` attr `stop_hold`, `no_slot` or `store_unreadable`) and the project
  one `stalled` owner question naming the cause and the command that clears it; the next pass raises neither again.
  A lane task that waits for a lane slot behind running lane tasks is not blocked and raises nothing. An active PR
  with a red gate, no running run and no running fix-lane task is not a live reason (a deadlock when nothing else
  runs). A task joining the lane gets `fix_queued` once (`source` attr `ci`, `owner` or `expedite`) and a starting
  lane task `fix_admitted`. The snapshot's per-project `fix_lane` is `{task, target, since, blocked_reason}` of the
  oldest open lane task; `blocked_reason` is set while a `fix_blocked` is newer than the last `fix_admitted`. A
  holds table that cannot be read is an error and `store_unreadable`, never "lane free".
- Source: owner task fanin-610 (2026-12-13). Test: `internal/model/liveness_fix_test.go`,
  `internal/sched/fix_block_test.go`. Mark: NEW.

**WD-28**
- Given: a project whose `budgets.state` sets a budget per phase (defaults: `reported` 2m, `gate_read` 2m,
  `review_start` 10m, `ci_pending` 2h, `ci_backlog` 8h (WD-33), `queued_blocked` 24h, `owner_reminder` 24h) and an open task in one phase:
  a running task whose latest run reported (`reported`, counted from the later of the newest `result_reported` and the run's newest move into `reported`, so work after a refused stop is no time in it); a gating task without a verdict of this gating stay and
  without a CI wait (`gate_read`; a gate that waits on pending checks between two reads counts as waiting); a gating task whose verdict misses only the review, no review run in flight
  (`review_start`); a gating task whose gate waits on pending checks (`ci_pending`); a queued task waiting on its
  `after` tasks, the active PR limit or the parked ceiling (`queued_blocked`); a `needs_owner` or `paused` task
  that is not retryable (`owner_wait`).
- Then: one `state_budget` timer per task, armed on every task state change and on every progress event of the phase
  (`result_reported`, `run_state`, `gate_verdict`, `gate_retried`, a review end, `queue_waiting`, `task_released`,
  `task_edited`, `question_answered`, ...) at the phase's start or newest progress plus its budget. `reconciled` never
  moves it. At the deadline the loop decides the phase again: not yet due, it arms the new end; due, it appends
  exactly one `budget_exceeded` (attrs `phase`, `budget_s`, `since`), counts
  `fanin_state_budget_exceeded_total{phase}` and notes it to the owner (WD-42). No later firing and no restart notes
  the same phase and start again; a progress event before the deadline moves it. A restart keeps each deadline. A
  gating task waiting for the go (green, ready) and a task whose lease (merge, pre-go, verify, review) drives it have
  no budget; their age shows only in `fanin_task_state_age_seconds` (fanin-536, OB-37). A failed arm never fails the
  applied event: the task is owed and the next timer pass arms it. A queued task whose first open `after` task is live
  (queued, running, gating, post_merge, needs_owner, paused) waits as planned and has no budget: a chain of 3 behind a
  running task notes nothing past the budget, a chain whose head is stuck is noted exactly once, for the head, and a
  waiter behind a canceled, failed, backlog or unknown task is the head, its budget counted from that task's state
  change. Which wait is live, and what the note names, is WD-38. A `queued_blocked` note is sent once per queued stay:
  a new wait kind sends no second one; `task_released`, `task_edited` or a new state start a new stay (fanin-1008).
- Source: owner task fanin-657. Test: `internal/sched/state_budget_test.go`,
  `internal/sched/state_budget_chain_test.go`,
  `internal/config/config_test.go`.
  Mark: NEW.

**WD-29**
- Given: a project with `loop_stall_after` set, a second scheduled project, every physical slot busy, and a ready
  fix-lane task admitted past the full lane (a fix of a running lane task) that therefore gets `no_slot`.
- Then: the task gets exactly one `fix_blocked` (`no_slot`) and one `stalled` question, and no further one on later
  passes: another project's liveness pass does not forget it, and the stall check does not close its question with
  "the project moved on" while no slot is free. When a slot frees (a running task ends), the lane task starts on
  the pass that event wakes, and its question closes.
- Source: owner task fanin-1017 (2026-12-15: about 30 events per second after an unpark). Test:
  `internal/sched/fix_block_test.go`. Mark: NEW.

**WD-30**
- Given: an open task and the reconciliation pass (WD-8). A task's drivers are, in this order: an open owner question
  (`question`); a `needs_owner`, `paused` or `failed` state, which the owner holds (`owner`); background work in
  flight: a live store lease, a gate turn, a PR read, a picker, a work save or a pending retry (`lease`); a verify of
  the reported run (`verify`, WD-35); a drain the next step waits for (`drain`, WD-34); a live run
  that is starting, working or stalled whose pane is not gone (`run`); an armed timer of the task other than its
  `state_budget` watchdog and the stale ones the pass disarms, or a WD-16 repair waiting out its backoff (`timer`);
  a hold that stops a gating task's merge (`hold`); a green, ready PR waiting for the go (`go`); a queued task's open
  `after` task (`dependency`); any other queued task, which the start pass takes when a slot frees (`queue`);
  a `backlog` task, parked until the owner promotes it or its milestone starts (`backlog`).
- Then: a task with none of them on two passes in a row gets exactly one `undriven` event (attrs `repair`,
  `task_state`, `state` of the run the event names; the detail says what was found), whatever more passes find, and
  a restart does not append it again. The task counts in `fanin_tasks_without_driver` on every pass it has no driver
  (once per task, a gap of WD-8 or WD-25 counted too). The `repair` is `take_report` for a running task whose
  reported run has a late `done_pr`, `retry_gate` for a task whose newest run is reported with a `done_pr`, else
  `resume`. The `undriven` event sends one high note (`State` `undriven`, the text naming `fanin task repair
  <id>`); the snapshot gives the task `undriven` `{since, repair, detail}` and the attention `undriven` (owner, so
  under "Needs you"; an open question still comes first) whose `repair` and reason name the command; `fanin why`
  answers `undriven` with the repair before any watchdog timer; the task's PR is parked (unpark `owner`), no
  longer an active slot. When the task has a driver again the pass appends one `driven` event (attr `driver`), and
  the attention, the flag and the parked class end. The exact fanin-567 shape (a running task, its run reported,
  its pane live, a late `done_pr` SC-20 already decided to keep) is flagged with `take_report`. A task with any one
  driver is never flagged. An episode a backlog task still has open ends on the next pass with one `driven` event
  (`driver` `backlog`) and no note.
- Source: owner task fanin-994 (gate visibility series, 2026-12-14; the gate stall of #606 and the undriven
  fanin-567). Test: `internal/sched/undriven_test.go`, `internal/model/pileup_test.go`,
  `internal/api/attention_test.go`, `internal/api/why_test.go`, `internal/notify/relay_test.go`,
  `internal/sched/backlog_test.go`. Mark: NEW.

**WD-31**
- Given: a task with an open undriven episode (WD-30) and the owner's `fanin task repair <id>`
  (`POST /api/v1/tasks/{id}/repair`).
- Then: fanind runs exactly the repair the `undriven` event named, in one transaction, and appends one `driven`
  event (attr `driver` `repair`): `take_report` stores the late `done_pr` as the run's result and appends
  `gate_retried`, so the gate starts; `retry_gate` appends `gate_retried` on the reported `done_pr` (a gating task
  moves back to running first); `resume` ends the open run canceled and queues the task. Nothing adopts on its own.
  The repair is refused with `ErrHasDriver` (HTTP 409) and a message naming why when the task has no open episode,
  a `driven` event came after it, an open question, a live lease or an armed driving timer exists, or the task's
  state or newest run moved since the flag; then nothing changes. A backlog task is always refused, its message naming
  `fanin task promote`: a repair never queues parked work.
- Source: owner task fanin-994. Test: `internal/owner/undriven_test.go`, `internal/sched/undriven_test.go`,
  `internal/api/repair_route_test.go`, `internal/owner/backlog_test.go`. Mark: NEW.

**WD-32**
- Given: a serial project (CH-58) whose holder task has just moved to `paused`, `needs_owner` or `failed` with its PR
  open, and the liveness pass of WD-14 runs before the holder's stuck question (OA-51) is asked.
- Then: the waiters' owner reason is live, because the stopped holder owes its own stuck question and the owner's
  answer there clears the wait; no project deadlock question is raised. A holder in any other state without an open
  question is still a deadlock.
- Source: owner task fanin-1043 (honeycomb-493 paused at 18:31 UTC on 2026-12-16 and the deadlock question for six
  waiting tasks came 0.5 s before its pause question). Test: `internal/model/serial_test.go`. Mark: CHANGES (new).

**WD-33**
- Given: a gating task whose stored gate reading of this gating stay shows the head's CI running, with the state
  budgets of WD-28 and `budgets.state.ci_backlog` (default 8h).
- Then: while every pending check run of the head is queued and none runs (a runner backlog), neither `ci_pending` nor
  `gate_read` runs out: the reading keeps `queued_since` (kept while the backlog holds on the same head) and the gate
  view says `CI on <head> waits for runners since HH:MM UTC`; past `ci_backlog` from `queued_since` fanind asks sends
  exactly one note of phase `ci_backlog` that names a runner backlog and recommends waiting, with no re-run anywhere
  in it. Queued and running checks mixed, or running checks only, are `ci_pending`, counted from the last reading
  change, and a started run that makes no progress still gets the re-run note at 2h. A stored reading with running
  checks is never a `gate_read` stall, even between two gate turns without a wait timer; a new head whose checks
  restart after a base update is progress. A reading older than the task's `state_since` is left out. The reading
  counts open checks as `queued` (check runs waiting for a runner) and `running` (the rest, commit statuses included);
  an unposted required check is neither.
- Source: owner task fanin-1078 (several identical "re-run the CI run" questions on one evening of saturated
  runners; a pr task in `gate_read` for 4h23m on 2026-12-20 while its CI ran and restarted after each merge to
  main). Test: `internal/sched/state_budget_ci_test.go`, `internal/gate/backlog_test.go`. Mark: NEW.

**WD-34**
- Given: a drain (`fanin drain`, a stop, or a deploy drain) and a task whose next step the drain refuses.
- Then: its state budget does not count: no `budget_exceeded` and no budget note, and
  `fanin_state_budget_held_total{cause="drain"}` counts the look. Work that goes on in the drain (a gate read outside
  a stop, a running CI, a worker) keeps its budget. After a process drain that ended inside `drain_timeout`, also by a
  restart, the budget starts anew; past `drain_timeout` it counts as before. The reported run has the driver `drain`,
  `fanin why` answers `hold` and names the deploy, and no `stalled` question or `fix_blocked` is raised while a drain
  holds worker starts.
- Source: owner task fanin-1585 (2026-12-23: a run reported one minute into the wait for a deploy and the owner was
  asked about its budget). Test: `internal/sched/state_budget_hold_test.go` (`TestStateBudgetDrain`,
  `TestDriverWaits`), `internal/sched/fix_block_test.go` (`TestFixBlockedInDrain`), `internal/api/why_test.go`,
  `internal/api/why_route_test.go`. Mark: NEW.

**WD-35**
- Given: a running task whose latest run reported while fanind's verify of that run is in flight.
- Then: the `reported` budget does not count and the task has the driver `verify`; `fanin why` answers `lease` and names the verify.
  Once the call ends, a budget that was
  due while it ran starts anew from the last look that held it; one not yet due keeps its old due time. A verify still in flight `push_verify_timeout` after the report counts from the report, so the owner is told.
- Source: owner task fanin-1585 (2026-12-23: "no driver on 2 passes" and a budget question for a run in
  `drain.verifying`). Test: `internal/sched/state_budget_hold_test.go` (`TestStateBudgetVerify`, `TestDriverWaits`),
  `internal/api/why_route_test.go`. Mark: NEW.

**WD-36**
- Given: a gating task with a red verdict whose fix round waits for a worker slot (CH-10).
- Then: the `ci_pending` budget does not count and no note is sent; `fanin why` answers `no_slot` and names the
  running tasks that hold the slots. A CI run that does not finish (verdict pending) keeps its budget.
- Source: owner task fanin-1585 (2026-12-23: the owner was asked to re-run a finished, red CI). Test:
  `internal/sched/state_budget_hold_test.go` (`TestStateBudgetSlotWait`), `internal/api/why_route_test.go`. Mark: NEW.

**WD-37**
- Given: a running or gating task whose newest run counts as `reported` while the agent of that run is still seen at work (its
  newest pane status is working, answered in the pane, or background work).
- Then: the run drives the task (WD-30 driver `run`), so no `undriven` event comes, and a `reported` state budget
  (WD-28) that runs out appends no `budget_exceeded` and notes nothing: its timer is armed again for one more budget.
  Once the agent has stopped or its status cannot be read, both come as WD-28 and WD-30 say.
- Source: owner task fanin-1646. Test: `internal/sched/head_carry_test.go`. Mark: NEW.

**WD-38**
- Given: the state budgets of WD-28 and a queued task whose recorded wait is `predecessor`, `active_pr` or
  `parked_ceiling`.
- Then: the `queued_blocked` budget runs only when nothing the task waits on moves. An `after` task stands for the end
  of its `superseded_by` chain: a failed one with a running replacement notes nothing, and `task_superseded` arms the
  waiter again, also one of another project. An `active_pr` wait has no budget while one PR that blocks this waiter
  (its lane, overlapping paths, the slots or the PR limit) is live: not parked, and queued, running or gating, also
  beside a paused one. Without a live blocker the clock runs; the note names the first stuck blocker, never a PR
  the waiter does not wait on. Without any blocker, the clock counts from when
  another task of the project last ended, merged or parked, or a hold was set, in every `serial_parallel` mode and
  under the active limit, also when the parked holder has no PR; a started task (one with a run) that is queued again
  or put back to backlog counts too, one that never ran does not; once every `after` task is done, from when the last of those ended. So a waiter silent for
  over a day is not noted at the moment its
  blocker leaves or parks, and is noted a full budget later if it
  still waits. A holder's state change, `hold_set` and `hold_lifted` arm the waiter again.
  `parked_ceiling` always runs the clock; its note says it waits for a free place among the open pull requests (UT-19).
  A note behind a named blocker says `It waits on <id>, which is <state>.`
  (`unknown` for a task the store does not know). A chain where nothing moves is noted exactly once, for its head. A
  reopened store keeps the deadline. A cycle of `superseded_by` links, or an unreadable chain, is an error of the
  pass and notes nothing; the arm is owed to the next pass, and a cycle keeps no other budget or timer from firing.
- Source: owner task fanin-1186 (a waiter was asked about after 24h although its failed predecessor had been
  replaced by a running task). Test: `internal/sched/state_budget_chain_test.go`,
  `internal/sched/state_budget_test.go`. Mark: NEW.

**WD-39**
- Given: a live run and a drain in which fanind answers new verify runs and pushes with 503 `draining`: the verify hold
  (RP-53), the full drain, or both in turn.
- Then: the time from the start of the drain until fanind takes them again is added to the run's `worker_max_wall`:
  a run live through 35 minutes of it ends at its limit plus 35 minutes, also when a restart ends the drain. A run
  started after the drain gets nothing, one started in it only the overlap. Time that the model quota (GH-65) held the
  run as well counts once. A canceled drain credits the time until the cancel, and a drain without a recorded end
  nothing after the start of the new process. The hold is recorded as `verify_hold_started`; a hold that ends without
  a full drain as `drain_ended` (`verify hold ended`), which moves no state budget (WD-34). A deploy drain credits
  nothing. An unreadable event log ends no run.
- Source: owner task fanin-1715 (a finished run was refused `fanin_push` for over half an hour and ended with `wall
  time spent`). Test: `internal/sched/wall_test.go` (`TestWallDrainCredit`, `TestVerifyHoldEvents`). Mark: NEW.

**WD-40**
- Given: a task in `needs_owner` with an open owner question, whose live run reaches `worker_timeout` or
  `worker_max_wall` and is not spared (WD-2).
- Then: the run ends `timed_out`, on its last run and with runs left alike; the task stays `needs_owner`, its timers
  are disarmed and no fresh run starts before the answer. The question stays answerable: a question of the ended
  worker (`fanin_ask`, scope, permission, dialog) is asked again as a `stuck` question with the same text and its
  options named in it, `redirect` recommended, whose text starts a fresh run; any other question stays as it is.
- And: the owner gets a note for the new question, whose text carries the answer command with its ID. An answer to it
  without a question ID and without text (`fanin answer <task> 1`) is refused with 409 `stale`, naming the new
  question and its options, and records nothing: the number may have been read from the old question, and here `1`
  cancels. A replaced scope question names its paths in the `fanin task scope <task> --add ...` command to run before
  the redirect, and no longer lists `Widen allowed_paths`.
- Source: owner task fanin-1731 (a timeout tried `needs_owner` to `paused`, and its project stood still for 37
  minutes). Test: `internal/sched/timer_failed_test.go` (`TestTimeoutWhileOwnerAsked`),
  `internal/sched/timeout_asked_test.go`, `internal/owner/answer_multi_test.go` (`TestWD40...`). Mark: NEW.

**WD-41**
- Given: a due timer of a task whose handler fails for another reason than the store.
- Then: the project is not held: the due timers of its other tasks fire and its queued tasks start in the same step.
  The task gets one `timer_failed` event that names the timer (attrs `timer`, `timer_id`) and the error. The timer is
  tried again after 30 s, then after twice the last wait each time, at most 30 min; repeated failures add no event, and
  a restart keeps the wait and the one event. `fanin why` names the timer, the error and the next try beside
  whatever holds the task. Once the handler succeeds, or the timer is disarmed, the failure is over; the next one
  starts anew. A store that cannot be read or written, also while the failure is recorded, holds the project for 30 s
  as before (FP-12), and so does a failing timer without a task.
- Source: owner task fanin-1731. Test: `internal/sched/timer_failed_test.go` (`TestTimerFailure`),
  `internal/api/why_route_test.go`, `internal/store/errors_test.go`. Mark: NEW.

**WD-42**
- Given: a task past a state budget of WD-28, in any phase, or a `budget` question left open by an older version.
- Then: fanind appends one `budget_exceeded` and sends one note that names the task, the phase, how long it lasts, the
  budget, the one thing it waits for and the recommended command. It opens no question and moves no task; a second
  pass adds nothing. At start an open `budget` question is closed by fanin as `superseded by the note`, once, without
  a new note. A task that nothing drives still gets its question (WD-30).
- Source: owner task fanin-1701 (2026-12-25). Test: `internal/sched/state_budget_note_test.go`,
  `internal/sched/state_budget_test.go`. Mark: CHANGES (new).

**WD-43**
- Given: a live run that asks the owner (a `fanin_ask` or scope question, a dialog, a transcript or permission
  question) and waits for the answer.
- Then: the time from the question until it is answered or closed is added to the run's `worker_max_wall`: a run that
  works 10 minutes, is answered after 5 hours and works on is handed over 90 minutes of its own time after its start
  plus the 5 hours, not before and not later. With several open questions the wait lasts until the last answer; time
  that a drain (WD-39) or the model quota (GH-65) covers as well counts once. A question still open ends now, and the
  timer looks again by the moved limit at the latest (`SlotRepoll` at the earliest); a restart of fanind keeps the
  credit, also when the worker repeats its ask and its hook beats. A question of an earlier run of the task, fanind's
  own unknown-status question, a question of another kind (`stuck`, ...) and a question the run worked through (a
  progress event after it and before the answer, not a `stall spared` one; heartbeats never decide) credit nothing.
  `worker_timeout`, the runs budget and the `wall time spent` reason stay as they are.
- Source: owner task fanin-1764 (two runs answered after five hours were paused minutes after the answer with
  `wall time spent`, having worked under half an hour). Test: `internal/sched/wall_asked_test.go`
  (`TestWallAskedCredit`, `TestWallAskedKinds`, `TestWallAskedCreditFaults`), `internal/sched/timer_failed_test.go`
  (`TestTimeoutWhileOwnerAsked`). Mark: NEW.

**WD-44**
- Given: a run that reports while many finished gate reads, verifies and worker events wait on a loop whose steps take
  seconds.
- Then: its task reaches the gate within a few steps and before the `reported` state budget: no `budget_exceeded`.
- Source: owner task fanin-1798 (2026-12-26: a reported run waited more than five minutes for `gating`). Test:
  `internal/sched/post_test.go` (`TestReportedRunBehindWaitingPosts`). Mark: NEW.
