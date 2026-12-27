## Restart safety

fanind may be restarted at any time (spec/sched-restart.md "Restart at any time"). The test restarts the daemon mid-run in
each phase, with a fake hc and the manual clock, and checks that the run is adopted: its own terminal is observed
again, no second worker is started, no second run exists.

**RP-1**
- Given: a worker working when fanind stops.
- Then: after the start the run is observed on its stored pane, no worker is started, the run stays `working`, its
  stall and timeout timers keep their due times and the stall ladder fires on the old schedule.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-2**
- Given: a worker idle with a live background footer, one footer wait counted and the await timer armed, when fanind
  stops.
- Then: the footer wait count and the await timer survive. hc emits the idle status again once observed: it counts
  no second wait and arms no second timer while one is armed. An await timer due before the status is known arms
  itself once more one footer wait later instead of ending the ladder step. The ladder then climbs one step per due
  timer as without the restart, to exactly one continue nudge.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-3**
- Given: a worker in a dialog with one open owner question when fanind stops.
- Then: the question stays open with its ID; the dialog hc emits again is not asked again and sends no second
  note; the owner's answer is pressed into the pane exactly once and closes the question.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-4**
- Given: a PR gating on pending CI, the gate's wait timer armed, when fanind stops.
- Then: the wait timer, the waits used and the loop state are unchanged after the start; the restart adds no gate
  verdict and no RED. When the timer fires on green CI the PR merges once.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-5**
- Given: fanin's review run in flight when fanind stops (its process dies with the daemon).
- Then: the review is run once more on the same head; the cut-off review counts as no verdict and nudges no
  worker; the PR merges once.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-6**
- Given: a merge in flight when fanind stops.
- Then: the resumed merge reads the PR first: shown merged, it goes to post-merge with one hook run and no second
  merge; still open, it merges once more after a re-gate. Neither path marks the task RED, loses the merge or
  leaves the loop state merging.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-7**
- Given: a run whose progress and `done_pr` result were committed while fanind was down.
- Then: after the start they are applied once: one gate verdict, one merge, one hook run, no second run or worker.
- Source: —. Test: `internal/sched/restart_phases_test.go`. Mark: CHANGES (new).

**RP-8**
- Given: the random-order driver: each step one seeded action (a task added, a worker result of any shape, a new
  head, CI green/red/pending, a review verdict, an owner answer, the clock moved by a multiple of the reconcile
  interval, a fanind restart), then the loop settles; 32 fixed seeds of 200 steps each.
- Then: the scheduler invariants (WD-8, and after each reconcile pass WD-25) hold after every step of every seed,
  except the seeds `knownFailing` lists with a reason; a failure names the seed and prints the step trace, one line per action.
- Source: arch review E19. Test: `internal/sched/random_test.go`. Mark: CHANGES (new).

**RP-9**
- Given: the driver with a test-only fault that disarms every stall timer after each step.
- Then: the invariant checker reports the running task without a timer, and the seed counts as broken.
- Source: arch review E19. Test: `internal/sched/random_test.go`. Mark: CHANGES (new).

**RP-10**
- Given: one seed driven twice.
- Then: both runs give the same trace; another seed gives a different one.
- Source: arch review E19. Test: `internal/sched/random_test.go`. Mark: CHANGES (new).

**RP-11**
- Given: a seed `knownFailing` lists.
- Then: while it still breaks an invariant the test passes; once it holds, the test fails and asks to remove the
  entry. Every entry carries a reason.
- Source: arch review E19. Test: `internal/sched/random_test.go`. Mark: CHANGES (new).

**RP-12**
- Given: the random-order driver on a store with a write hook, a seed replayed once per write index n, once with a
  crash at write n (that write and every later one fail, the scheduler stops and a fresh one starts on the same DB
  file) and once with a single failed write n; 4 seeds in `make ci`, every seed with `-sched.crash=all`.
- Then: after the restart the scheduler invariants hold, and no PR head is merged twice, no merge runs its hook
  twice, no head gets two green verdicts; a failure prints the replay command with seed, mode and index.
- Source: arch review E19. Test: `internal/sched/crash_test.go`. Mark: CHANGES (new).

**RP-13**
- Given: a merge on the owner's go, with the store crashing at each of the merge's writes in turn, up to the release
  of the merge lock.
- Then: after the restart the merger was called exactly once; a merge the forge already reports is finished without
  a second call.
- Source: arch review E19. Test: `internal/sched/crash_merge_test.go`. Mark: CHANGES (new).

**RP-14**
- Given: the same merge with the crash at a write between the hook's start and its end.
- Then: the post-merge hook ran at most once; a hook cut off by the crash is not run again but held for the owner.
- Source: arch review E19. Test: `internal/sched/crash_merge_test.go`. Mark: CHANGES (new).

**RP-15**
- Given: a step that fails on a store write and leaves a task without its activity, e.g. a lost gate-read lease.
- Then: the retry after `RetryAfter` also runs the reconciliation pass, which starts the lost activity again; it does
  not wait for the next `ReconcileEvery`.
- Source: arch review E19. Test: `internal/sched/reconciler_test.go`, `internal/sched/crash_merge_test.go`. Mark: CHANGES (new).

**RP-16**
- Given: fanind in drain (`fanin drain` or a stop).
- Then: the scheduler records one `drain_started` event, takes no new lease but a gate read's and a merge's (RP-41;
  each refusal is logged and counted) and spawns no worker; a reported head's PR hygiene, a review, a pre-go check,
  the picker, a plan and a triage do not start. In a stop no gate read or merge starts either.
- Source: —. Test: `internal/sched/drain_test.go`. Mark: CHANGES (new).

**RP-17**
- Given: SIGTERM while a review is in flight.
- Then: the review runs to its end and posts; then the loop stops and fanind exits. With nothing in flight the loop
  stops at once.
- Source: —. Test: `internal/sched/drain_test.go`. Mark: CHANGES (new).

**RP-18**
- Given: a stop whose activities outlive `drain_timeout`.
- Then: at the deadline fanind cancels what is left, records one `activity_cut` event per cut activity (kind and
  subject in the detail) and exits; the cut activity posts nothing.
- Source: —. Test: `internal/sched/drain_test.go`. Mark: CHANGES (new).

**RP-19**
- Given: the config key `drain_timeout` and the systemd unit.
- Then: `drain_timeout` defaults to 40m; a value not above zero or not below the unit's `TimeoutStopSec=45min`
  fails validation, naming the key, the value and the rule. The unit sets `KillMode=mixed` and `TimeoutStopSec=45min`.
- Source: —. Test: `internal/config/drain_test.go`. Mark: CHANGES (new).

**RP-20**
- Given: fanind in drain.
- Then: `POST /api/v1/drain` (owner) switches drain on and answers ok, again too. Reads keep serving and the snapshot
  says draining and lists the verify runs in flight. Commands that start work (go, resume, promote, project resume,
  task add, verify init, a run's verify and push) answer 503 `draining`; a verify or push already running finishes.
- Source: —. Test: `internal/api/drain_route_test.go`. Mark: CHANGES (new).

**RP-21**
- Given: fanin's review finished and wrote `<run dir>/review-<head>.json`, but fanind stopped before the loop took
  the verdict; the review lease names that file.
- Then: the start applies the verdict from the file once, through the same path as a live result, and drops the
  lease: one `review_result`, no second review, no worktree cleared; the PR merges once.
- Source: arch review E02. Test: `internal/sched/reconciler_test.go`, `internal/sched/restart_results_test.go`, `internal/store/lease_test.go`.
  Mark: CHANGES (new).

**RP-22**
- Given: fanin's review in flight when fanind stops, so no result file exists.
- Then: the start releases the review's worktree through the reaper's removal function (`clearLeftover`'s guard) and runs the review again
  on the same head at once; the task ends with one `review_result` and the PR merges once.
- Source: arch review E02. Test: `internal/sched/restart_results_test.go`, `internal/review/leftover_test.go`,
  `cmd/fanind/review_test.go`. Mark: CHANGES (new).

**RP-23**
- Given: the review lease's result file is unreadable or malformed (not JSON, another head or run, an unknown
  verdict).
- Then: it is never a verdict: the start records a `review_failed` event naming the file, clears the worktree and
  runs the review again; the one `review_result` comes from that run.
- Source: arch review E02. Test: `internal/sched/restart_results_test.go`. Mark: CHANGES (new).

**RP-24**
- Given: the post-merge hook ended and wrote `<run dir>/hook-<pr>.json` (exit code, finished_at, last line), but
  fanind stopped before it recorded the end.
- Then: the start records the outcome once from the file: exit 0 is `hook_finished`, lifts the running hold and ends
  the task `merged #<n>`; any other exit is `hook_failed`, keeps the hold as `failed: <last line>` and ends the task
  `ERROR #<n>: post-merge hook failed: <last line>`. The hook does not run again.
- Source: arch review E02. Test: `internal/sched/reconciler_test.go`, `internal/sched/restart_results_test.go`, `internal/hook/hook_test.go`.
  Mark: CHANGES (new).

**RP-25**
- Given: the post-merge hook cut off by the stop, so no result file exists (or it is malformed), and no retry is
  due: the project sets `hook.retry: false`, the attempt cut was already the retry, or the merge has no recorded
  head (RP-26).
- Then: today's handling stays: `hook_failed`, the running hold kept and the task ends `ERROR #<n>: post-merge hook
  cut off by a fanind restart; the deploy state is unknown; ...`.
- Source: arch review E02. Test: `internal/sched/restart_results_test.go`, `internal/hook/hook_test.go`.
  Mark: CHANGES (new).

**RP-26**
- Given: the post-merge hook lease found at start without a result file, `hook.retry` true (the default) and the
  cut attempt was the first (one `hook_started` since the task's `merged`).
- Then: the stale merge lock is released and the hook runs once more under the lock with `FANIN_HOOK_ATTEMPT=2`, the
  same `FANIN_HOOK_RUN_ID` and `FANIN_MERGE_SHA` (MG-21), keeping the running hold. Exit 0 lifts it and ends the task
  `merged #<n>`; a failed attempt 2 keeps the hold as `failed: <last line>` like any failed hook. A second cut
  (two `hook_started` without an end) ends in RP-25's unknown-state hold. `hook.retry: false` keeps RP-25 and runs no
  second attempt.
- Source: arch review E43. Test: `internal/sched/restart_results_test.go`, `internal/config/config_test.go`.
  Mark: NEW.

**RP-27**
- Given: a store error inside a merge, with `merge.retry_attempts` (default 3).
- Then:
  - Before the forge merge (lock, re-gate, holds), the merge runs again after a backoff of 1, 2 and 4 min.
  - After a successful forge merge, only the record (merged event, `post_merge`, hook) is retried; `Merger.Merge`
    is never called again, so the PR merges once and records one `merged` event. This holds as well when the
    append of the `merged` event itself fails (a failing insert): the record is retried.
  - Each retry is a `merge_retried` event with `attempt` and `reason=store_error` and counts in
    `fanin_merge_retries_total{reason}`; after the last attempt the merge is a failed step as before (WD-25).
- Source: arch review E04. Test: `internal/sched/merge_retry_test.go`. Mark: NEW.

**RP-28**
- Given: fanind stops (ctx cancelled) while the loop runs a posted answer, a drain or a step, or while it waits.
- Then: `Run` returns nil before its next step; no step, flush or wake runs on the cancelled ctx, so a stop never
  turns into failed store calls.
- Source: fanin-758 (coverage that moved between runs). Test: `internal/sched/stop_test.go`. Mark: NEW.

**RP-29**
- Given: a task whose events set its decision facts (newest gate verdict, review rounds, nudges per name, runs that
  reported since the last move), then a loop state drop and a fanind restart.
- Then: `Store.DecisionFacts` answers the facts the event log gives, from the `task_loop` row; the facts-only row is no
  loop state.
- Source: arch review E14. Test: `internal/store/loopfacts_test.go`. Mark: NEW.

**RP-30**
- Given: a store from before migration 0069 with a running task's events and loop state.
- Then: the migration backfills the facts of every task from its events, so they match what the event log gives
  (the fixture DB), and the loop state rows stay as they were.
- Source: arch review E14. Test: `internal/store/loopfacts_test.go`. Mark: NEW.

**RP-31**
- Given: an unknown task, a known task without a `task_loop` row, or one whose `nudges` or `reported_runs` JSON is broken.
- Then: the unknown task has no facts (its log has no events); the others are `ErrNotFound` or `ErrCorrupt`; an event onto a broken fact fails its transaction.
- Source: arch review E14. Test: `internal/store/loopfacts_test.go`. Mark: NEW.

**RP-32**
- Given: a task whose events set its timer, handover and restart facts (newest result or gate retry, newest owner go,
  merged head and post-merge hook state, verify step and last failed step, newest run errors) and its runs' facts
  (newest result, run state, progress and verify outcome), then a loop state drop and a fanind restart.
- Then: `Store.DecisionFacts` and `Store.RunDecisionFacts` answer the facts the event log gives, from the `task_loop` and
  `runs` rows.
- Source: arch review E14. Test: `internal/store/restartfacts_test.go`. Mark: NEW.

**RP-33**
- Given: a store from before migration 0071 with a task's and its runs' events.
- Then: the migration backfills those facts from the events once, so a restart resumes exactly as before; a task
  without events keeps empty facts.
- Source: arch review E14. Test: `internal/store/restartfacts_test.go`. Mark: NEW.

**RP-34**
- Given: an unknown run, a task without a `task_loop` row, a broken `run_errors` JSON, or a verify progress event with
  both a step and an outcome or an unknown outcome.
- Then: `ErrNotFound`, `ErrNotFound`, `ErrCorrupt` (an error onto it fails its transaction), and the append fails
  with `model.ErrInvalidAttrs`; never a default fact.
- Source: arch review E14. Test: `internal/store/restartfacts_test.go`. Mark: NEW.

**RP-35**
- Given: a task's facts are stored and its event log is gone.
- Then: the gate-read cut-off, the go while down, the result resume, the post-merge hook resume and the handover
  decide from `task_loop`, `runs` and `run_progress`; none reads `Store.Events`. A run's handover reads the same
  text from its progress record as from the progress events of a run from before the record.
- Source: arch review E14. Test: `internal/sched/restartfacts_test.go`, `internal/sched/progress_record_test.go`.
  Mark: NEW.

**RP-36**
- Given: a task without a `task_loop` row.
- Then: the gate-read cut-off, the go while down, the post-merge hook resume and the handover fail with
  `store.ErrNotFound`, never a default decision.
- Source: arch review E14. Test: `internal/sched/restartfacts_test.go`. Mark: NEW.

**RP-37**
- Given: a stalled run and its progress event, applied by a fanind that crashes while applying it, five times.
- Then: each start counted its attempt in `event_failures` before the apply, so the sixth start quarantines the event
  (`event_quarantined`) without applying it, deletes the row and moves the cursor past it; the in-memory counter is gone.
- Source: arch review E38. Test: `internal/sched/event_failures_test.go`, `internal/store/eventfailures_test.go`. Mark: NEW.

**RP-38**
- Given: an event whose apply crashed fewer than `EventAttempts` times, then succeeds.
- Then: its `event_failures` row is deleted with the save of the cursor past it and no `event_quarantined` event is written.
- Source: arch review E38. Test: `internal/sched/event_failures_test.go`, `internal/store/eventfailures_test.go`. Mark: NEW.

**RP-39**
- Given: the store refuses the write that counts an event's attempt.
- Then: the step fails and holds the project without applying the event (no apply without a counted attempt); once the
  store writes again, the event is applied.
- Source: arch review E38. Test: `internal/sched/event_failures_test.go`. Mark: NEW.

**RP-40**
- Given: an event whose apply is cut short by a stop of ctx (or held by a drain, `drain.ErrDraining`).
- Then: the attempt counted before the apply is given back, so `event_failures` holds no more attempts than before and
  repeated holds or graceful shutdowns never quarantine an event that did not fail.
- Source: PR review of RP-37..34. Test: `internal/sched/event_failures_test.go`, `internal/store/eventfailures_test.go`. Mark: NEW.

**RP-41**
- Given: fanind in a drain without a stop (`fanin drain`).
- Then: a finished run's gate is read and a PR whose gate is green merges, post-merge hook included; no
  `drain_started`-refusal is logged for them. A queued task starts no worker. A merge that fails is reported as
  without a drain and the drain goes on. In a stop neither a gate read nor a merge starts, so the stop ends once
  what is in flight did.
- Source: owner task fanin-923. Test: `internal/sched/drain_test.go`. Mark: NEW.

**RP-42**
- Given: a red gate of a PR task while fanind drains.
- Then: no worker fix round starts (no nudge, no fix round counted); the gate is read again every `SlotRepoll` and
  the round starts on the first red read after the drain ended.
- Source: owner task fanin-923. Test: `internal/sched/drain_test.go`. Mark: NEW.

**RP-43**
- Given: the reconciliation pass repairs a gate wait without a gate read, and the gate read's lease is refused
  (drain or a lease still held).
- Then: no `reconciled` event is written and the repair is not counted; the pass goes on with the next task, and
  the next pass tries the repair again. A repair that went through writes `reconciled` after the read started.
- Source: owner gate analysis 2026-12-13. Test: `internal/sched/reconcile_loop_test.go`. Mark: NEW.

**RP-44**
- Given: a run is handed over (a spent budget, a stall, a resume) and its run directory holds a `tail.txt`.
- Then: the follow-up run's prompt carries the last `HandoverTailLines` (40) non-blank lines of that file; the file
  of the ended run stays whole until the sweep removes the directory (SW-20). A run without the file hands over
  `NoTail`. The directory is kept while the task is open, so every follow-up finds it.
- Source: owner task fanin-750 (2026-12-14). Test: `internal/sched/runtail_test.go`. Mark: NEW.

**RP-45**
- Given: the task phase table (`model.PhaseTransitions`).
- Then: every `model.TaskPhase` belongs to exactly one `TaskState` (`Phase.State()`), each state has at least one
  phase, every edge of the table either stays in its state or follows an allowed state change, and the table holds
  exactly the listed edges; a change to the same phase is always allowed, any other is `CanTransitionPhase` false.
- Source: owner task fanin-492 (arch review E07). Test: `internal/model/phase_test.go`. Mark: NEW.

**RP-46**
- Given: a task row from before migration 0098 (`tasks.phase` empty), in any case of the restart analysis in sched-phases.md.
- Then: `sched.DerivePhase(task, loop, leases)` maps each case to one phase (a merge in flight `merging`, a held
  merge `merge_locked`, phase `reading` or a gate state `gate_wait_ci`, phase `checking` `gate_ready`, a review
  in flight `gate_review`, nothing in flight `pr_open`, a running hook `merge_hook`, a running task `working` or
  `gate_fix`), and the scheduler's start writes it once into every task without a phase; without a phaser nothing
  is written.
- Source: owner task fanin-492 (arch review E07). Test: `internal/sched/phase_test.go`. Mark: NEW.

**RP-47**
- Given: a write of a task's state, loop state or lease.
- Then: the derived phase is stored in the same transaction, each state change of a transaction as its own step. A
  change the table does not list fails the write with `model.ErrPhaseTransition` naming the task and both phases,
  rolls the transaction back and is counted in `fanin_phase_violations_total` (RP-49); a write rolled back for
  another reason counts nothing. A phase that cannot be written or read fails the write, never a guess.
- Source: owner task fanin-492 (arch review E07); enforced by owner task fanin-493. Test:
  `internal/sched/phase_test.go`, `internal/store/phase_test.go`. Mark: NEW.

**RP-48**
- Given: the harness after every step, and the random driver (RP-8) over a whole seed.
- Then: every task's stored phase equals `DerivePhase` of its stored rows; a stored phase the rows do not give is a
  violation naming the task, both phases.
- Source: owner task fanin-492 (arch review E07). Test: `internal/sched/random_test.go`,
  `internal/sched/invariant_test.go`. Mark: NEW.

**RP-49**
- Given: a write of a task's state, loop state or lease (a transaction, a lease take, end or drop) whose derived
  phase change `model.PhaseTransitions` does not list.
- Then: the write fails with an error wrapping `model.ErrPhaseTransition` (and `model.ErrTransition`) that names the
  task, both phases and the allowed ones; nothing of it is stored, the phase stays, and the refusal is counted in
  `fanin_phase_violations_total`. The step that wrote it fails like any store error: an event's handler holds its
  project, is retried after `RetryAfter` and the `EventAttempts`-th failure quarantines the event with the refused
  transition in its detail (FP-11).
- Source: owner task fanin-493 (arch review E07). Test: `internal/sched/restart_phase_table_test.go`,
  `internal/store/phase_test.go`. Mark: NEW.

**RP-50**
- Given: a restart, with an open task in any `model.TaskPhase` (one fixture per phase, written through the store's
  phaser), with and without an armed gate timer.
- Then: the start resumes the task by its stored phase, read with its state after the run resume: each phase has one
  resume function, and it names the same next action the case analysis by task state and loop state gave before
  (nothing, take the result again, recover the blocked task, first gate read, gate read now, leave it to the armed
  timer, keep the held merge, merge again, end the merged task by its hook facts). A stored phase of another state or
  an unknown phase fails the start (`sched.ErrPhaseMismatch`, `store.ErrCorrupt`), never a guess; a task with no
  stored phase resumes by the phase `DerivePhase` gives.
- Source: owner task fanin-493 (arch review E07). Test: `internal/sched/reconciler_test.go`, `internal/sched/restart_phase_table_test.go`. Mark: NEW.

**RP-51**
- Given: an `owner_go` given while fanind was down and before the project's event cursor, its event pruned from the
  log; a store from before migration 0102 with `owner_go` events.
- Then: the go's head is a task fact (`task_loop.owner_go_head`, set by the newest `owner_go`, kept by a loop drop,
  backfilled by 0102 from the event's attrs), and the restart applies the go for that head without reading the event
  log: the ready head merges once, a go for an older head is refused and nothing merges.
- Source: owner task fanin-493 (arch review E07). Test: `internal/sched/restart_phase_table_test.go`,
  `internal/store/ownergo_test.go`. Mark: NEW.

**RP-52**
- Given: a merge in flight or a merge a hold paused, written as the loop state of a gating task; a store from before
  migration 0103 whose `task_loop` row has `merging` or `held` set, or whose stored phase is `merging` or
  `merge_locked` without them.
- Then: `task_loop` has no `merging` or `held` column; the stored phase keeps them (`merging`, `merge_locked`), and
  every read of a loop state gives them back from it (`Merging`, `Held`), so a later write of the task's state or
  leases derives the same phase and the restart resumes to the same action as before (merge again, keep the held
  merge). A merge lease alone is no merge in flight in `gating`. Migration 0103 writes the phase the dropped columns
  gave and clears a `merging` or `merge_locked` they no longer give, for the start's backfill to derive; a task in
  another state keeps its phase. Without a phaser the flags are not kept. No new behaviour: the restart tests
  (RP-50) and the random driver (RP-8, RP-48) are its failure-path coverage.
- Source: owner task fanin-494 (arch review E07). Test: `internal/store/loopfold_test.go`,
  `internal/sched/loopfold_test.go`, `internal/sched/phase_test.go`. Mark: NEW.

**RP-53**
- Given: a verify run in flight, then a drain that is no stop (`POST /api/v1/drain`, `fanin drain`).
- Then: fanind holds new verify runs only. A new `fanin_verify` and a push answer 503 `draining` and run no step; a
  review still takes its lease and a worker still spawns, no `drain_started` is recorded, and commands that start work
  are served. The snapshot's `drain.stage` is `verify_hold`, `fanin deploy ready` fails and names the verify run,
  and self-deploy triggers no second deploy.
- Source: owner hotfix, 2026-12-24. Test: `internal/drain/hold_test.go`, `internal/verify/inflight_test.go`,
  `internal/api/drain_hold_test.go`, `internal/sched/drain_hold_test.go`, `internal/selfdeploy/selfdeploy_test.go`,
  `cmd/fanin/cmd_drain_test.go`, `cmd/fanind/verifydrain_test.go`, `scripts/render/freshness.test.js`. Mark: NEW.

**RP-54**
- Given: the verify hold (RP-53).
- Then: when the last verify run in flight ends (pass, fail, timeout, busy, or its caller hung up and its process ended),
  or the hold reaches `self_deploy.verify_hold_max` (RP-59), the hold becomes the full drain with no gap a verify run
  could start in: one `drain_started`, a new lease is refused with `sched: draining, background work not started`
  (RP-16), `drain.stage` is `draining`, and `fanin deploy ready`
  passes once nothing is in flight.
- Source: owner hotfix, 2026-12-24. Test: `internal/drain/hold_test.go`, `internal/verify/inflight_test.go`,
  `internal/api/drain_hold_test.go`, `internal/sched/drain_hold_test.go`. Mark: NEW.

**RP-55**
- Given: no verify run in flight.
- Then: a drain is the full drain at once, without the hold.
- Source: owner hotfix, 2026-12-24. Test: `internal/drain/hold_test.go`. Mark: NEW.

**RP-56**
- Given: the push guard hook, whose verify tier runs outside the verify route.
- Then: a `git push` in the hold or the full drain is denied with the drain's text and runs no step; a guard tier in
  flight when the drain starts keeps the hold until its step ended or the hold's limit stopped it (RP-59), and is not
  killed by the restart.
- Source: owner hotfix, 2026-12-24. Test: `internal/guard/drain_test.go`. Mark: NEW.

**RP-57**
- Given: the verify hold.
- Then: `fanin drain --cancel` ends it and verify runs are taken again; the runs in flight are kept, the limit stops
  none of them (RP-59). A stop turns it into the full drain at once; a
  cancel after that is refused, as fanind is stopping.
- Source: owner hotfix, 2026-12-24. Test: `internal/drain/hold_test.go`, `internal/drain/holdmax_test.go`,
  `internal/sched/drain_hold_test.go`. Mark: NEW.

**RP-58**
- Given: a terminal blocked on a dialog page whose task has no open question when fanind stops.
- Then: after the start the page the screen shows is asked exactly once, with one note.
- Source: owner task fanin-1750. Test: `internal/sched/dialog_pages_test.go`. Mark: NEW.

**RP-59**
- Given: the verify hold (RP-53) with one or several verify runs in flight, and `self_deploy.verify_hold_max` (default
  5m, also without `self_deploy`; a value that is no duration above zero fails validation).
- Then: once the hold has lasted that long on the injected clock, each run in flight is stopped as interrupted by the
  deploy: its step's process group is killed where it runs, a heavy step stops waiting for the host lease, no later
  step starts, the call answers `drain.ErrInterrupted` and no outcome is recorded, so it is never a failed verify, a
  verify failure or a fix round. On a worker host the kill runs on that host over ssh, not only on the local `ssh`
  client, and the call returns only after it. The host lease is released only once the host confirmed the step's
  process group gone: killed, or already gone (a local step's group the runner ended with the cut counts as gone and
  logs nothing), so a repeat after a cancel (RP-60, RP-63) is the only step alive. A kill that finds no group file
  (the step is just starting) leaves the cancel marker; the wrapper that starts afterwards removes it and never runs
  the step. A kill that fails (ssh error, its 30 s limit, no readable process group) is no step gone: it is logged
  (`verify: cannot end the step the drain cut`), the call still answers `drain.ErrInterrupted` and the drain's count
  ends, but the group file stays and the lease stays held, so no second heavy step starts on that host; fanind repeats
  the kill every minute until the host confirms the group gone, then releases the lease (`verify: the step the drain
  cut has ended`). After a restart nothing repeats it; the group file stays in the worktree's git dir. With the run's
  end at the same time the kill runs once and the ended run wins.
  The hold becomes the full drain at once, logged with the runs it stopped, and the restart follows. A
  `fanin drain --cancel` inside the hold keeps the runs; a verify after a later cancel is not stopped.
- Source: owner task fanin-1770 (live 2026-12-26: a 21-minute hold). Test: `internal/drain/holdmax_test.go`,
  `internal/verify/inflight_test.go`, `internal/verify/cutkill_test.go`, `internal/verify/cutkill_integration_test.go`,
  `internal/config/config_test.go`. Mark: NEW.

**RP-60**
- Given: a `fanin_verify` or `fanin_push` that the hold or the full drain refused, or whose verify the limit stopped.
- Then: fanind stores it with the head of the run's worktree (a push with its branch, title and body) and answers 503
  `draining` with a text that names the head, says fanind runs it again by itself once after the restart and sends the
  result to the pane, and tells the worker not to call it again in a loop nor to report blocked for it; a head that
  cannot be read stores nothing and keeps the plain drain text. After the restart fanind runs each stored call once
  with the run's token, through the same verify service and push guard as the routes, and sends the result, refusal
  or error into the worker's pane. A head that moved drops the call with no run and no message; a head that cannot be
  read runs nothing and tells the worker, with the error, to call again. A repeated push counts as in flight in the
  drain until it returns, so a drain started during its delivery holds. A worker that makes the call again itself
  and gets an answer, also a refusal, takes it over: the stored call is dropped.
- Source: owner task fanin-1770. Test: `internal/drain/repeat/repeat_test.go`, `internal/drain/repeat/cancel_test.go`,
  `internal/api/repeat_route_test.go`, `internal/verify/head_test.go`, `internal/store/repeat_test.go`,
  `cmd/fanind/repeat_test.go`. Mark: NEW.

**RP-61**
- Given: a stored repeat of a run (RP-60).
- Then: a `blocked` report of that run with reason `env_broken` or `verify_red_outside_diff` is refused with 409 and
  the text that fanind repeats the call; nothing is recorded. `needs_secret` and `needs_decision` are taken, and once
  the repeat is gone the blocked report is taken too.
- Source: owner task fanin-1770. Test: `internal/report/repeat_test.go`. Mark: NEW.

**RP-62**
- Given: stored repeats (RP-60) and a restart that crashes or fails, so the old build starts again on the same store.
- Then: the repeats survive and run once on the next start. A repeat that was started when the process died is not run
  a second time; the worker is told to call the tool again. A fanind that drains again keeps the repeat for the next
  restart. A run that ended, before the replay or while its call ran, gets nothing, and ending the run or its task
  deletes its repeats. A stop of fanind during the repeated call still deletes its row, and a newer call of the same
  kind stored while the repeat ran is kept for the next replay. A newer call stored after the replay listed the rows
  and before it started one is the call that runs, with its own head and text; a row taken over in that gap runs
  nothing and tells nothing.
- Source: owner task fanin-1770. Test: `internal/drain/repeat/repeat_test.go`, `internal/drain/repeat/cancel_test.go`,
  `internal/store/repeat_test.go`. Mark: NEW.

**RP-63**
- Given: stored repeats (RP-60) and a drain that is canceled instead of restarting fanind (`fanin drain --cancel`, or
  `deploy-self.sh` after a failed deploy).
- Then: fanind runs each stored call once right after the cancel, as after a restart, sends the result into the
  worker's pane and deletes the row. A call stored while the cancel happens (after its refusal, before its row) runs
  as soon as it is stored.
- Source: owner task fanin-1770 (review of PR #1068). Test: `internal/drain/repeat/cancel_test.go`. Mark: NEW.
