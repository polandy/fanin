# Scheduler: reactor and components

The reactor (`Scheduler`), the five components it embeds, the required `Deps` and the reactor loop. Index and shared context: [sched](sched.md).

## Components (E13)

`Scheduler` is the reactor; five components hold their own code and state and are embedded in it by value
([ADR-0028](../adr/0028-scheduler-components-embedded.md)). Each calls the rest of fanind only through its host
interface, defined next to it and implemented by `Scheduler`; `New` binds each to the scheduler's `Deps`.

| Component | Files | State it owns | Host |
| --- | --- | --- | --- |
| `MergeQueue` (MG) | `merge_queue.go`, `merge_serial.go`, `merge_after.go`, `merge_ci.go`, `merge_policy.go`, `merge_regate.go`, `pre_go.go` | `goAgain`, `readyHead`, `askedHead`, `goHead`, `mergeErr`, `policyRefused`, `movedRounds`, `syncs` | `mergeHost` |
| `GateControl` (GH) | `gate_control.go`, `gated.go`, `gate_ungated.go`, `regate.go`, `broken_gate.go`, `review.go`, `review_record.go`, `review_blockers.go`, `review_nudge.go`, `shape_pr.go`, `shape_pr_red.go`, `shape_pr_read.go`, `head_retry.go`, `ci_hold.go`, `ci_adopt.go` | `headReads`, `filesReads`, `reviewed`, `reviewFails`, `nudgedReview`, `fresh`, `descOnly`, `reviewDrain`, `ciReading`, `ciUnread`, `sharedReds` | `gateHost` |
| `Timers` (WD, AW) | `timers.go`, `timer.go`, `timer_fire.go`, `nudge.go`, `nudge_record.go`, `stalled.go`, `timeout.go`, `runaway.go`, `liveness.go`, `fix_waiters.go` | `stalled`, `stallCause`, `stallWake`, `deadlocked`, `fixBlocked` | `timerHost` |
| `Reconciler` (RP, WD-8, WD-9, WD-16, WD-30) | `reconciler.go`, `progress.go`, `repairs.go`, `driver.go`, `reconcile_defer.go`, `restart.go`, `restart_result.go`, `restart_hook.go`, `resume.go`, `stuck.go`, `lease.go` | `reconcileAt`, `deferredSince`, `inflight`, `unreported`, `cutReviews`, `hookResults`, `repairs`, `quiet`, `gateSince`, `undriven`, `driverless`, `prReading`, `saving` | `reconcileHost` |
| `Admission` (SP, PK, CH, FP-12) | `admission.go`, `dispatch.go`, `dispatch_spawn.go`, `dispatch_hold.go`, `slots.go`, `slot_wait.go`, `pileup.go`, `parked.go`, `pickfallback.go`, `busy.go` | `picking`, `gaps` | `admissionHost` |

- **Scheduler keeps** the reactor: `Run` (`sched.go`), the event dispatch (`events.go`: `applyEvent`,
  `applyStoreEvent`, `reported` and `reconcile`, which forgets an ended task's entries in every component's maps),
  the step (`step.go`), the hand-off to the loop goroutine (`post.go`: `post`, `postWithin`, `goCounted`) and the
  loop-state write (`loop_state.go`: `transition`, `flushLoop`, `loopState`, `restoreLoop`). These read or write
  the state of every component, so they belong to none; the `Reconciler`'s restart reads the stored rows and hands
  each to `restoreLoop`. `Deps` and the package errors are in `deps.go`.
- **Shared loop state** stays on `Scheduler`: among it `held`, `busy`, `gates`, `heads`, `slotWaits`, `stuckReads`,
  `descReview`, `watched`, `stopped`, `saved`, `cursors`. A component reads or writes it through a host accessor
  (`heldMerges`, `busyTurns`, `gateStates`, `slotWaiting`, `watchOf`, `paused`, `savedLoops`, `cursorOf`, ...;
  `host.go`) that returns the live map or makes the one change, so the move changes no behaviour. `slotWaits` is
  used only by `Admission` but stays, because test literals of `Scheduler` set it.
- **Owned state the reactor reads.** The scheduler's own code reads a component's fields through the embedding
  (`s.reconcileAt` in `Run`, `s.picking` in `start_now.go`); another component asks its host (`isPicking`,
  `inflightLeases`, `undrivenFlagged`).
- **Calls between components** go through the host too: `GateControl` reaches `MergeQueue.goAgains` and
  `Timers.rearm`, the `Reconciler` reaches `MergeQueue.ownerGo` and `GateControl.reviewFailsOf`, and `Admission`
  reaches `Reconciler.takeLease` and `Timers.runaway` as host methods, which the scheduler offers through the
  embedded component.
- **Split on the move.** A moved function over the gocognit limit is split into helpers with the same control
  flow (ADR-0028); the second step split eleven (`fill`, `nextTask`, `spawnRun`, `watchParked`, `laneHolders`,
  `loadOf`, `reconcileAll`, `reconcileGaps`, `resume`, `applyStoreEvent`, `commitLoop`), and `lint.gocognit` in
  `quality/baseline.json` drops from 110 to 99.
- **Tests.** `merge_queue_test.go`, `gate_control_test.go`, `timers_test.go`, `reconciler_test.go` and
  `admission_test.go` test each component with a small fake host and a real SQLite store, no harness. A test that
  builds a bare `&Scheduler{...}` literal and reaches moved code wraps it in `wired(...)`, which binds the
  components as `New` does.

## Required dependencies (FP-21 to FP-24)

`New` validates `Deps` after it has read the projects: with no `loop: fanin` project nothing is required. Each
required field left nil is named in one `ErrMissingDep` (`Deps.Store, Deps.Runtime ... unset`), so a forgotten wiring in
`cmd/fanind` stops fanind at start, not in production. A nil optional logger or callback gets a no-op in `New`
(`fillOptional`), so the code calls it without a nil check. The test `TestDaemonWiringDeps` builds fanind's real
`Deps` and asserts `New` accepts them (FP-24).

A field is **required** when nil leads to a panic, an error on every run or a stuck state; **optional** when nil is a
defined behaviour of its own. A nil collaborator whose absence is such a behaviour (for example `Outages` nil is the broken
gate GH-56, `OCDeliver` nil asks the owner) stays nil: replacing it by a no-op would change that behaviour. Its row says
what nil does.

| Field | Class | Nil means |
| --- | --- | --- |
| `Config` | value | no projects |
| `Store`, `Runtime`, `Picker`, `Files`, `Clock` | required | panic on the first task, run or timer |
| `OCDeliver`, `OCReview` | required with an opencode project (`worker_kind`, `fallback`, `review_kind` or a quota candidate `opencode`) | the owner is asked (OC-1, OC-6): an opencode task never delivers |
| `Log`, `Beat`, `Waiting`, `BeforeSpawn` | optional, no-op in `New` | discarded logs, no watchdog beat, no hooks |
| `Notify` | optional, log notifier in `New` | the note is only logged |
| `Temp` | optional, nil leaves each worker fanind's `TMPDIR` | no run temp directories (SP-39, SW-22) |
| `Planner`, `Worktrees`, `Skills`, `Legacy`, `Installer` | optional, nil is the stated behaviour | plan, Claude-spawn or verify-init tasks fail closed (PL-2, SP-12, VF-24); no skill cleanup (VF-58); a setup pauses (VF-59) |
| `Merger` with `Hook` and `StateDir` | optional; set together | merges nothing; otherwise `ErrMergeDeps` |
| `Gates`, `Unpushed`, `Busy`, `Cleaner`, `PreGo`, `BaseCI`, `CIRuns`, `Outages`, `Triage`, `CIFixes`, `Usage`, `FailLog`, `MainTests`, `ReviewText`, `Branches`, `Opener`, `PRs`, `Reviewer`, `Verifier`, `Arbiter`, `Scopes`, `Clashes`, `BaseSync`, `Hygiene`, `Owner`, `Milestones` | optional, nil is the stated behaviour | the feature is off or left to the owner (field comments in `deps.go`) |
| `Stats`, `Timings`, `Drain`, `Reap`, `Quota` | optional | the type's own nil-safe methods; `Quota` defaults to a fresh backoff |
| `ReloadWait` | optional | zero is the default wait |

## Reactor

`Scheduler.Run` reads the event cursors, resumes the live runs, then repeats one step until ctx ends. A step:

1. reads the store events after the cursors in batches of `EventBatch` (256) and applies each to its project;
2. applies the runtime events the observers sent (`WorkerRuntime.Observe`);
3. fires the due `stall`, `worker_timeout` and `await` timers, and the gate timers of a gating analysis;
4. fills the free slots of every project;
5. runs the reconciliation pass when it is due (see [Reconciliation](sched-reconcile.md#reconciliation-wd-8)).

Between steps the loop blocks on the next store commit (`Store.Changed`), a runtime event, a finished picker or
start, the earliest armed timer, the next reconciliation pass, or ctx. Only Run's goroutine touches the
scheduler's state. Pickers, starts and observers run in `safego.Go` and hand their result back to the loop.

**One turn (OB-46).** Whatever woke the loop, it then takes every post that waits at that moment, one after the other
on the loop goroutine and in the order they came, before the next step (`takePosts`, `post.go`). So a result waits for
one or two steps, however many workers, gate reads and verifies finish together. A turn takes at most `PostsPerTurn`
(64) posts; the rest follow after the next step, so a stream of posts never keeps a step, a due timer or a drain
waiting. Once ctx ended no further post runs, and a drain or stop asked for meanwhile begins before the next post. The
loop state is flushed and the end of a drain is checked after each step, not after each post.

A post must not rely on a step between it and the post before it: the events that an earlier post of the turn wrote are
in the store, but not applied yet. A post therefore decides on what it reads from the store (task and run state,
leases, the merge line), and a kept view falls with the first write. Two things needed the step and carry their own
replacement: a reload that removes a project applies the stored events first (CR-17), and each post feeds the watchdog
(WD-12).

A step that changes no row parks: `Store.Changed` moves only when a commit changed one, so the loop does not wake
itself and the next step waits for an outside wake. A check that runs on every step reads before it opens a
transition: `hold_passed` of an expedited task under a ci hold is looked up first, and a recorded pass writes nothing
(SQ-51).

A step reads the tasks of a project once, whoever asks (SQ-52). `Scheduler.view` keeps the project's tasks and the
runs of its unfinished ones together with the `Store.WriteCount()` taken before the read, and answers from memory
while the count stands; the slots of the ended tasks (`loadOf`) and the start now tasks (one read for all projects)
are kept the same way. Any counted commit, of the loop or of another goroutine, drops them all: the next reader reads
again, also within the same step. The count moves right after the commit and `Store.Changed` after the count, so a
step that ran between the two is followed by one that sees the write. A failed read keeps nothing. A kept view is
read-only: a caller that sorts or changes tasks works on a copy (`Store.ReadyOf` returns one). Only the loop goroutine
uses the kept reads; a background read, such as the clash listing through `openPRs`, reads the store itself.

A store read or write that fails is logged as `sched: step failed, retrying` and retried after `RetryAfter` (30 s,
on the injected clock). The failed write changes nothing, so a run is never ended because the store refused a
write. The retry also runs the reconciliation pass, so a step cut off by the failure (a lost lease, a missed
timer) is repaired then, not at the next `ReconcileEvery` (RP-15). Only an unreadable event cursor, or a failure while resuming, ends `Run` with an error.

- **Per-project hold (FP-12).** A failure that belongs to one project (an event of it, a store fault of its timer,
  its slot fill, a hand-off to the owner of one of its runs, its merge) holds that project only, logged with its
  `project`. A held project reads, fires and fills nothing until `RetryAfter` has passed; the others keep moving and the loop wakes
  at the hold's end. A timer of one task whose handler fails for another reason than the store holds only that timer
  ([sched-timers](sched-timers.md#a-timer-whose-handler-fails-wd-41), WD-41). A store read that serves every
  project (the events, the due timers) holds the whole loop.
- **Event cursor (FP-10).** Each scheduled project has its own cursor in `event_cursors`: every event of the
  project up to it is applied. An event moves its project's cursor once its handler returns; the cursor is
  written in the transaction of the loop's next transition or after the step (`Store.SaveEventCursors`, which
  signals no change). So an event committed before a stop or crash is applied after the restart, and an event
  may be applied twice when the stop falls between its effect and the cursor write; every handler is idempotent
  (state guards and leases). A project without a stored cursor (the first start, a new project) starts at the
  last event.
- **Loop goroutine (CH-41, WD-26).** The loop makes no forge, `gh`, git or `hc` call for the overlap rank; it
  reads the cache that background reads fill. Calls still made inline, each a follow-up to move off the loop the
  same way: `PRGates.For` and the gate reader's `PR`, the red-verdict reads (`ReviewText`,
  `BaseChecks`), `BusyProbe.Busy`, `WorkerRuntime.Observe`/`Prompt` and `Notifier.Notify`. The forge reads among them
  resolve the repo with `git remote get-url`, which waits for the clone's git lock. The test fakes fail any other
  adapter call made on the loop goroutine, every removal of the reaper included (`internal/sched/loopguard_test.go`).
  A failed CI log is never read inline (GH-114): the test harness wraps every log reader with the guard, so a fake
  that does not report itself is caught too.
- **Slow step (OB-24).** Each step phase and each posted result is timed on the injected clock; one that takes
  `SlowStep` (5 s) or longer logs `sched: slow loop step` at warn with `phase` and `took`.
- **Poison event (FP-11).** An event whose handler fails `EventAttempts` (5) times in a row is quarantined: an
  `event_quarantined` event naming its seq, type, run and error is written with the project's cursor past it, the
  owner gets the same text as a note (`notified` or `notify_failed`), and `sched: event quarantined` is logged.
  The project's later events then move. A stop by ctx counts no failure.
- **Persisted attempts (RP-37..39).** The count lives in `event_failures` (`seq`, `project`, `attempts`,
  `last_error`), not in memory. Before it applies an event the scheduler commits `attempts + 1` in its own
  transaction (no signal), so a crash during the apply counts; if that write fails the step fails and the event is
  not applied. The save of the project cursor past an applied event deletes its row in the same transaction (no write of its own per event); a failure stores its error. At the `EventAttempts`-th failure,
  or on a start that finds more than `EventAttempts` attempts counted (every earlier one crashed), the event is
  quarantined and its row deleted in the same transaction. A stop by ctx or a drain hold gives its counted attempt
  back (RP-40): such an event never failed, so neither a hold retried every step nor a graceful shutdown consumes
  quarantine attempts.
