# Scheduler spec

Status: implemented in `internal/sched` and wired into `cmd/fanind` for every project with `loop: fanin`.
Direction: [concept](../concept.md) D1, C-LOOP, C-SLOTS and C-BUDGET. Scenarios: PK-3 to PK-6, SP-8, SP-32, SP-10, SP-11,
LN-1 to LN-6, CH-6 to CH-8, WD-1 to WD-3, WD-5, WD-10, WD-11, FP-3, FP-6, AW-10 to AW-13, GH-11, GH-12, GH-20, MG-1 to MG-5, MG-8, FP-21 to FP-24.

`fanind` is the event loop. The owner session only answers. The bash orchestrator keeps every project with
`loop: bash` (the default), and `fanind --shadow` keeps importing the bash state of those projects only.

## Components (E13)

`Scheduler` is the reactor; five components hold their own code and state and are embedded in it by value
([ADR-0028](../adr/0028-scheduler-components-embedded.md)). Each calls the rest of fanind only through its host
interface, defined next to it and implemented by `Scheduler`; `New` binds each to the scheduler's `Deps`.

| Component | Files | State it owns | Host |
| --- | --- | --- | --- |
| `MergeQueue` (MG) | `merge_queue.go`, `merge_serial.go`, `merge_after.go`, `merge_ci.go`, `merge_policy.go`, `merge_regate.go`, `pre_go.go` | `goAgain`, `readyHead`, `goHead`, `mergeErr`, `policyRefused`, `movedRounds` | `mergeHost` |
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
| `Planner`, `Worktrees`, `Skills`, `Legacy`, `Installer` | optional, nil is the stated behaviour | plan, Claude-spawn or verify-init tasks fail closed (PL-2, SP-12, VF-24); no skill cleanup (VF-58); a setup pauses (VF-59) |
| `Merger` with `Hook` and `StateDir` | optional; set together | merges nothing; otherwise `ErrMergeDeps` |
| `Gates`, `Unpushed`, `Busy`, `Cleaner`, `PreGo`, `BaseCI`, `Outages`, `Triage`, `CIFixes`, `Usage`, `FailLog`, `MainTests`, `ReviewText`, `Branches`, `Opener`, `PRs`, `Reviewer`, `Verifier`, `Arbiter`, `Scopes`, `Clashes`, `BaseSync`, `Hygiene`, `Owner`, `Milestones` | optional, nil is the stated behaviour | the feature is off or left to the owner (field comments in `deps.go`) |
| `Stats`, `Timings`, `Drain`, `Reap`, `Quota` | optional | the type's own nil-safe methods; `Quota` defaults to a fresh backoff |
| `ReloadWait` | optional | zero is the default wait |

## Reactor

`Scheduler.Run` reads the event cursors, resumes the live runs, then repeats one step until ctx ends. A step:

1. reads the store events after the cursors in batches of `EventBatch` (256) and applies each to its project;
2. applies the runtime events the observers sent (`WorkerRuntime.Observe`);
3. fires the due `stall`, `worker_timeout` and `await` timers, and the gate timers of a gating analysis;
4. fills the free slots of every project;
5. runs the reconciliation pass when it is due (see [Reconciliation](#reconciliation-wd-8)).

Between steps the loop blocks on the next store commit (`Store.Changed`), a runtime event, a finished picker or
start, the earliest armed timer, the next reconciliation pass, or ctx. Only Run's goroutine touches the
scheduler's state. Pickers, starts and observers run in `safego.Go` and hand their result back to the loop.

A store read or write that fails is logged as `sched: step failed, retrying` and retried after `RetryAfter` (30 s,
on the injected clock). The failed write changes nothing, so a run is never ended because the store refused a
write. The retry also runs the reconciliation pass, so a step cut off by the failure (a lost lease, a missed
timer) is repaired then, not at the next `ReconcileEvery` (RP-15). Only an unreadable event cursor, or a failure while resuming, ends `Run` with an error.

- **Per-project hold (FP-12).** A failure that belongs to one project (an event of it, its timer, its slot fill, a
  hand-off to the owner of one of its runs, its merge) holds that project only, logged with its `project`. A held
  project reads, fires and fills nothing until `RetryAfter` has passed; the others keep moving and the loop wakes
  at the hold's end. A store read that serves every project (the events, the due timers) holds the whole loop.
- **Event cursor (FP-10).** Each scheduled project has its own cursor in `event_cursors`: every event of the
  project up to it is applied. An event moves its project's cursor once its handler returns; the cursor is
  written in the transaction of the loop's next transition or after the step (`Store.SaveEventCursors`, which
  signals no change). So an event committed before a stop or crash is applied after the restart, and an event
  may be applied twice when the stop falls between its effect and the cursor write; every handler is idempotent
  (state guards and leases). A project without a stored cursor (the first start, a new project) starts at the
  last event.
- **Loop goroutine (CH-41, WD-26).** The loop makes no forge, `gh`, git or `hc` call for the overlap rank; it
  reads the cache that background reads fill. Calls still made inline, each a follow-up to move off the loop the
  same way: `PRGates.For` and the gate reader's `PR`, the red-verdict reads (`ReviewText`, `FailedLog`,
  `BaseChecks`), `BusyProbe.Busy`, `WorkerRuntime.Observe`/`Prompt`/`Stop`, the reaper's `Worktrees.Remove`/
  `DeleteBranch`/`RemoveDetached` and `Notifier.Notify`. The test fakes fail any other adapter call made on the
  loop goroutine (`internal/sched/loopguard_test.go`).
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

## Slots (C-SLOTS)

A project has `max_parallel` slots, numbered from 1. A slot is used by the latest run of every task that is
neither queued nor ended while that run is `starting`, `working` or `stalled`, and by every running picker. The
live run of a task that waits on the owner (`needs_owner` or `paused`) keeps its slot number but counts against no
slot, so a blocked task never starves the queue (AW-30); a run the owner resumes counts again, even past
`max_parallel`. So does the run of a task in `gating` or `post_merge` (or with a merge in flight): the worker is
idle while CI, review and merge run, so it takes no slot and the next queued task starts (CH-9). A new run starts
once fewer than `max_parallel` count and gets the lowest number no live run or picker has. The live run of a queued
or ended task counts against no slot but keeps its number until its worker is closed, so no other run takes it. A task
has one live run: a start cancels the task's earlier live runs and closes their workers, and the store refuses a run
on a slot another live run of the project holds (SP-31). An unreadable run is an error, never a free slot.

### Serial projects (CH-58, CH-59)

A project with `serial: true` runs one task at a time through its merge. Every started task of the project that
holds a PR (`model.HeldPR`: a reported `done_pr` or a continued `pr`, in any state but done, canceled or
`post_merge`) or whose newest run is live (`model.HeldOpen`: not queued, not ended, run `starting`, `working`,
`stalled` or `reported`) holds the project: running, asking the owner (`needs_owner`), `paused`, `failed` with its
PR open, `gating`, waiting for a merge behind a hold, or in a fix round. `openPRsOf` adds such a PR-less holder for a
serial project only, and `model.Admit` refuses every other ready task while any holder is open, whatever its PR class
and priority (a `high` task no longer passes a parked PR) and whatever `max_parallel`, `max_active_prs` or
`max_parked_prs` allow; AW-30 and CH-9 still free the slot count, but the serial rule holds the next task back. Let
through, as in the PR lane, are the holder itself, a task that continues its PR (same `pr` or `branch`), a plan task
and the fix lane, so the fix task of a ci hold still unblocks a merge-held holder (MG-8). The project frees on the
holder's merge (`post_merge`), cancel, or once it ends without a PR or live run (done, or failed after its run
ended); the next step then starts the next task. The refusal is a `SkipActivePR` skip with `Serial` set: its reason is
`waits (serial project: PR #<n> of <task> is open)` (or `<task> is open` without a PR), the waiting text
`waits on <task>: serial project, one task at a time through its merge`. A holder that waits on the owner is an owner
reason, live while the project has an open owner question; without one the liveness check raises the deadlock
question as for the parked ceiling. The default `false` keeps the rules above; the API snapshot reports the setting
as `project_info.serial` and applies the same rule to its waiting reasons.

#### Disjoint tasks beside the holder (CH-60 to CH-62)

`serial_parallel: disjoint` (default `off`, read only with `serial: true`) lets a serial project run more than one
task through its merge when their files cannot meet. `limits(p)` sets `model.Limits.Disjoint`, `Slots`
(`max_parallel`) and `Overlap` (`scope.PathsOverlap`); `openPRsOf` gives each holder its task's `allowed_paths`
(`OpenPR.Paths`). `model.Admit` then admits a ready task beside the holders only when it has `allowed_paths`, every
holder has them too, no holder's list overlaps its own (CH-61), and fewer than `max_parallel` tasks hold the project.
The PR limits `max_active_prs` and `max_parked_prs` stay out of it, as under plain `serial`; every holder, a parked
PR as much as a live run, counts against `max_parallel` until it merges, is canceled or ends, so the project never
has more than `max_parallel` tasks in flight. A refusal is the serial `SkipActivePR` skip with `Overlap`
(`waits (serial project: paths overlap <task>)`, queue view `paths overlap <task>`, text `waits on <task>: paths
overlap <task>, which holds the serial project`), with `Unscoped` for a task without `allowed_paths` (`a task without
allowed_paths runs alone`), or with `Holders` at `max_parallel` (`at most <n> disjoint tasks at a time through their
merge`). The picker tries tasks in the same order as before and skips a refused one, so a disjoint task behind an
overlapping one still starts. Fix lane, plan tasks and a holder's continuation pass as in CH-58. Without an
overlap judge `Admit` treats every pair as overlapping (fail closed). The API snapshot reads the setting from
`project_info.serial_parallel` (empty while off) and applies the same rule to its waiting reasons.

A running holder's scope can grow (CH-62). fanind's own widening already refuses a file in another open task's
`allowed_paths` (SC-4, SC-30); in a disjoint project that refusal becomes `scope.RefusedSerialHolder` and goes to the
owner like any other refused widening (a scope question, or the worker's question left open) instead of the
replacement of SC-14, so no running task is canceled or replaced for it. The owner's own `fanin task scope` stays the
owner's call and widens as before; a task queued meanwhile is then judged against the widened list.

#### One task per lane (CH-64 to CH-69)

`serial_parallel: lanes` (read only with `serial: true`) splits a serial project into the lanes of its `lanes`
setting, a list of `{name, paths}`: the one lane without `paths` is the default lane. One task per lane holds the
project at a time, under the same holder rule as `serial` (a live run or an open PR, parked or not), so a UI task
and a backend task go through their merge side by side while two tasks of one lane never do. `limits(p)` sets
`model.Limits.Lanes` (the lane names) and `DefaultLane` from `config.Project.LanesOn`; `openPRsOf` gives each holder
its task's lane and fix-lane mark (`OpenPR.Lane`, `OpenPR.FixLane`). `model.Admit` then admits a ready task when no
holder outside the fix lane is in its lane; a task or holder whose lane is empty or no longer configured counts as
the default lane. The in-flight cap counts per lane (CH-69): holders of other lanes never count against a task, so
five gating backend PRs leave the ui lane free and every lane with a ready task gets its slot through its merge;
`max_parallel` (the lane count) still caps the running workers, and a gating holder takes no slot (CH-9). A refusal
is the serial `SkipActivePR` skip with `Lane` and a holder of that lane as `Wait` (reason and waiting text
`waits on <task>: lane <name> busy`, queue view `lane <name> busy`), which `fanin why`, the snapshot's waiting line
and `fanin status`'s lane line all show; the project-wide `serial project, at most <n> disjoint tasks at a time
through their merge` is the disjoint rule's and never names a lanes project's wait. `allowed_paths` play no part in admission: files both lanes may touch (`docs/**`,
`docs/dev/openapi.yaml`) are allowed in both, and a conflict there goes through the usual base merge (GD-9, MG-7),
never a hold. The picker tries tasks in the usual order and skips a refused one, so the highest-priority ready task
of a free lane starts and a waiting task of one lane never blocks the other. The fix lane keeps its own slots
(CH-19): a fix-lane task neither waits on a lane nor holds one. A plan task and a holder's continuation pass as in
CH-58. Scope widening keeps its plain rule (SC-4, SC-14); `RefusedSerialHolder` (CH-62) stays a disjoint rule.
A lane holder that goes `needs_owner` is parked and frees its lane (CH-77): in a lanes project a holder in state
`needs_owner` whose newest gate verdict is not green holds no lane, so the next queued task of that lane starts while
the owner has not answered. This holds while at most `max_parked_prs` holders wait on the owner (the count is the
parked PRs only the owner unparks, as for the ceiling); one more and every such holder keeps its slot as before. A
holder whose gate is green is about to merge and keeps its lane, and so does any other parked holder (paused, failed,
a hold, a fix, a reserve wait). When the owner answers, the task is a holder again: it continues its PR (CH-8), so it
starts ahead of every new start of its lane, which waits on it again. A strictly serial project (`serial: true`
without lanes) never parks a holder this way. An unreadable verdict is an error, never "green" or "red".

`config validate` refuses lanes that cannot run (CH-67): `lanes` without `serial_parallel: lanes` (an old list of
lane names stays the retired key of LN-2), `serial_parallel: lanes` without `serial: true`, fewer than two lanes, a
lane name twice, not exactly one lane without paths, an invalid path, `max_parallel` other than the lane count, or
`max_active_prs` below it.

A task's lane (`tasks.lane`) is set at intake (CH-65): `fanin task add --lane <name>` (or `lane` in the request)
names it and must be a lane of the project, else intake derives it: the first lane, in config order, whose paths
cover every code path of the task, its `allowed_paths` minus `config.SharedLanePaths` (`docs/**`,
`cmd/**/testdata/**`, `quality/**`), else the default lane; a task without code paths falls into the default lane.
A path is covered when every file it may name matches a lane glob (`pathglob.Covers`, judged conservatively: a
`**` of the task's path only under a `**` of the lane's). A project without lanes stores none. Widening a task's
scope later leaves its lane alone; `fanin task lane <task> <name>` (`POST /api/v1/tasks/{id}/lane`, CH-66) re-tags a
queued task and logs `task_edited` with `edited: lane <old> -> <new>` (`none` for a task without one).

The API snapshot reads the lanes from `project_info.lanes` and `default_lane` (with `serial_parallel: lanes`),
carries each task's `lane`, and applies the same rule to its waiting reasons; the queue view carries each entry's
`lane` and shows it as a chip; `fanin status` prints one line per lane under the project: its holders or `free`, the
count of its queued tasks and the first one's waiting line (CH-68).

A gate return (`gating` to `running`: a fix, review, conflict or regate nudge, or a diagnosis run) is a start and
needs a free slot (CH-10). Without one, `redPR` leaves the task in `gating`, remembers it in `awaitSlot` and arms a
gate poll; `fill` reserves a slot for each waiting return before it starts a queued task, so a red PR goes before
new work, and arms the poll at once when a slot frees. The first `awaitSlot` of a wait appends `slot_wait_started`
(the run of the return) with the reason `ready task skipped: no slot` and logs `ready task skipped` (class `self`, event
`a slot frees`); a re-poll of the same wait appends nothing, a restart may append it again, and the stats
derivation counts a repeat inside an open wait once. `returnMax` lets a gate return use `max_parallel + return_slots`
(plus `fix_lane_slots` for a fix-lane task), while `fill` starts new work only below `max_parallel`, so the
`return_slots` are for returns alone; with the default 0 a return waits as above (CH-54). The wait ends at the task's next state change (SF-29). The
liveness check of every project, paused ones too, appends `queue_waiting` (attr `kind`, a `model.WaitKind` from
`model.WaitingOf`) when the dominant wait kind of a queued task changes (SF-31). The last recorded kind is the `queue_wait` row of the task: the store upserts it and appends the event in one
transaction only when the kind differs, and deletes the row once the task leaves `queued`. A pass over one project
never touches another's rows, and a restart records nothing again. The fix lane returns through the extra slot. The counts come
from the stored task and run states, so a restart keeps them (CH-11). Lanes are gone: neither the
agent name nor any other identifier carries a lane (LN-1 to LN-4).
When every slot is used, the fix task of a ci hold still starts, on slot `max_parallel + 1`: the runs that fill
the slots may be the very runs the hold blocks, and they free no slot until it is lifted (MG-8).

## Choosing a task

`fill` takes the project's ready tasks in order: `high` priority first, then tasks that continue an open PR (`pr`
set), then owner tasks, then tasks whose `allowed_paths` match no changed file of an active PR of the project, then the
oldest (SCENARIOS CH-6, CH-7, CH-25). The overlap rank (`internal/sched/overlap.go`) defers a task, never skips it: it starts when
nothing else of its class is ready. The fix lane, a task continuing a PR and a task without `allowed_paths` never
overlap. The rank reads only the loop's cache of each active PR's changed files (CH-41): a background read (the
forge seam behind `PRs` lists them) posts them back, requested at most once per `OverlapRefresh` (1 min) per PR and
never awaited. An entry that is missing, older than `OverlapFresh` (5 min) or failed ranks as without the rule; a
failed read logs a warning once. A task's `after` waits bind whatever its priority, since only ready tasks
are ranked. It skips a task that a picker holds and a task
that a hold blocks. A ci hold lets its fix task through, and `dispatchHold` also lets an expedited fix-lane task
(`tasks.fix_lane` and a `task_expedited` event) pass every ci hold, never a stop hold; its first pass logs and appends
`hold_passed` once per task. Its merge stays under `MergeHold` (MG-8).

A project has at most `max_active_prs` active and `max_parked_prs` parked fanin PRs (SCENARIOS CH-8, ADR-0004); a
serial project admits no second task while one holds it, unless `serial_parallel: disjoint` admits one whose paths
overlap no holder's or `serial_parallel: lanes` one of a free lane (see [Serial projects](#serial-projects-ch-58-ch-59)).
The PR lane is separate from the slots: a gating PR holds a lane place but no slot, so `max_active_prs` must be
greater than `max_parallel` for gating to free anything (`config validate` warns, CH-12).
A started task that is not done, canceled or merging holds the PR its newest run reported (`done_pr`), else the `pr`
it continues, or, with `after` and no PR yet, a PR-less slot. `internal/sched/pileup.go` classifies each (`openPRs`)
and `model.Admit` decides: active = running, gating or queued; parked = paused, `needs_owner`, failed or gating with
a merge hold, with a reason and unpark trigger from `parkOf` (a hold or waits only on base checks: `hold_lifted`;
a suspect wait: `fix_merged`; else `owner`). `nextTask`, `picked` and the stalled-loop `skipOf` all call it. An
ordinary task waits at `max_active_prs` and is refused at `max_parked_prs`, which counts only the parked PRs whose
trigger is the owner; the others are named in the reason (`not counted, waiting on a hold or fix: …`) and never
raise the ceiling, nor do they count for the ceiling question or the liveness check (CH-38); let through are the
holder itself, a task that continues that PR (same `pr` or `branch`), a plan task and the fix lane. A chain task (`after`) has no
exemption. An unreadable task, run, hold or suspect row fails the step and spawns nothing.

The fix lane (`fixLane`) is the fix task of a ci hold plus every open task with `tasks.fix_lane` set: the suspect
fix of `queueSuspectFix` and a task added with `--fix-for`. It takes the extra slots (`fix_lane_slots` past
`max_parallel`), and `fixLaneBusy` holds a task back once that many other lane tasks run, are gating or are being
picked; a parked one holds no slot: paused, `needs_owner`, failed, or gating behind a hold that stops its merge,
classed by `model.ClassOf` as the PR lane does (CH-19, CH-20, CH-26). The fix task of an active ci hold is never
refused by `fixLaneBusy`; `fill` lets it take one physical slot past `max_parallel + fix_lane_slots`
(`holdFixExtraSlots`), given to no other lane task (CH-28). A ready lane task that waits for a slot gets the skip
`fix_lane` (waiting kind `fix_lane`), whose reason names the lane tasks that hold the slots (CH-27). An unreadable
hold answer fails the step and starts nothing (CH-29). A lane task that fixes a running lane task (`--fix-for`, found by `fixDepth` through `FixWaiters`) is not refused by `fixLaneBusy` for a full lane, one level deep (`model.MaxFixDepth`, CH-55); a deeper one is never started and gets `fix_blocked` with the reason `depth` and one owner question (CH-56). Waiting lane tasks start in lane
order, `tasks.fix_lane_seq` (set once when the task joins the lane, migration 0043, so a restart keeps it); `Expedite`
never refuses for a full lane, the task queues behind the others (CH-21, CH-22) and a store error is returned (CH-23). `--fix-for <task|pr|hold>` records a suspect test and a wait for the target, so
`resumeFixWaiters` queues it again once when the fix merges (BR-6); a hold target only marks the lane.

Start now (CH-63): `fill` first runs `fillStartNow`, before the ordinary pass and also for a paused project. It
takes the ready tasks with `tasks.start_now` (`Store.StartNowTasks`; set by the owner's expedite with `now`, OA-95) in
lane order and starts each on the lowest free slot number (`load.anySlot`): past `max_parallel`, `fix_lane_slots`,
the hold fix's extra slot, the gate-return reservations, the serial rule and the PR limits (it is a lane task, so
`model.Admit` lets it through) and a pause; every start now is an owner intervention, so the slots it overruns are
bounded by the owner's own presses. It skips a task a picker holds, one backing off after a network failure or waiting
on the quota, and one a hold keeps back (`dispatchHold`: a stop hold stops it, a ci hold passes as for any expedited
task). A task blocked by `after` is not ready, so start now waits for its dependency. The start appends `fix_admitted`
(`fix lane task started now by the owner`), and the task's move to running clears the mark, so a later retry waits in
lane order again.

One fix-lane task per red cause (CH-39): a lane task records its cause in `fix_causes` (`model.FixCause`: the digest
cause key when fanind made the task and a test is named, test names and repository file paths read literally from its
text with `model.CauseOfText`; a task without a record is read from its own text). `store.EnterFixLane` is the one
way into the lane for `Expedite`, `--fix-for`; `queueSuspectFix` and `setCIHold` call `LaneMatch` first and return
or adopt the open task instead of creating a second one. A match is the same key, a shared test name or a shared
file, never a check name alone. Without `force`, a match leaves the task queued with `tasks.duplicate_of` set
(`store.Ready` skips it), appends `fix_duplicate`, and `noteDuplicate` prompts the open task's live worker with the
duplicate's text (`DupNoteHeader`). `settleDuplicates` runs on the open task's `merged` (duplicates cancelled and
superseded by it) and on its failed or canceled state (the oldest live duplicate enters the lane, the others are
re-pointed to it). A store error reading the lane tasks or a cause aborts the transaction: nothing is marked.

`model.Admit` lets a `high` task through the parked ceiling, and the ceiling reason lists the parked PRs that hold it.

`watchParked` (`internal/sched/parked.go`) raises one `parked` question when a ready task is refused at the ceiling
and a parked PR that only the owner unparks has no open question of its own (`ownerParked`; the question names those
PRs), and one per fix-lane task that parks, naming the chain it blocks, unless the task has an open scope question (SC-32): one question per cause. Each closes once its cause is gone. The board
shows a waiting task under `next` with `blocked` and `waits (active PR #<n> of <task>)`. A `stop` hold (MG-9, GH-20)
comes first: it keeps even the tasks the limits let through.

- An owner task spawns at once and never runs the picker (PK-6). A review follow-up is one (OC-45).
- Any other task first runs the picker in `internal/pick` ([headless picker](headless-picker.md)). Its slot is
  held in memory while the picker runs.
  - A pick spawns with the picked hint and model.
  - `NOTHING` moves the task through running to done with detail `idle: <reason>`, and starts no worker (PK-3).
  - A failed pick spawns with an empty hint, so the worker chooses its own task (PK-4).
- The model follows `config.WorkerModel`: the owner's model, then the project's, then the picked one, then the
  kind's default. A kind without models gets none (PK-5).
- A pause with an expiry (`resume_at`) ends in the `pauses` loop phase: once the clock reaches it the scheduler
  runs `AutoResume` (`project_resumed`, detail `auto`) and un-stops the project; the next wake is armed for the
  earliest `resume_at`. A manual resume deletes the row and so the expiry; a restart reads it from the store (FP-13..FP-15).
- A pending pause is consumed before the picker and again in the spawn transaction. The project then starts no
  worker until `project_resumed`. The stop is stored: the consumed flag keeps its `project_pauses` row with
  `consumed_at`, and `Run` restores every such project as stopped on start, so a daemon restart spawns no worker
  there (SCENARIOS FP-2).
- A pause, pending or consumed, never holds an expedited fix-lane task: the lane still starts its tasks, one at a
  time (a second waits until the first parks or ends), and nothing else. A fix task does not consume a pending
  pause, and its merge, failure or park does not lift it; only `resume` or the expiry does. `fanin status` shows
  `project paused (fix lane open)` while the lane has an open task (SCENARIOS FP-20).

## Spawn

A Claude worker starts with `--permission-mode auto` and the run's deny list and hooks ([ADR-0019](../adr/0019-workers-in-permission-mode-auto.md)).

One transaction writes the run row in state `starting`:

- ID `<task>-run-<n>`;
- agent `<task>-<n>`, where n is one past the task's latest run, so a failed run's number is never reused. A name
  over herdr's 32 characters of `[a-z0-9_-]` becomes `<prefix>-<8 hex of sha256(task)>-<n>` (`AgentName`, SP-14);
- the task moves to running.

Then, in the background:

1. `RunFiles.Prepare` writes `runs/<run>/mcp.json` next to the store. It is mode 0600 and holds the run token.
2. `Worktrees.Prepare` (`internal/worktree`) readies the run's worktree for a Claude worker (SP-12), see below.
3. `WorkerRuntime.Start` starts the worker there.

A task with `branch` continues that pushed branch (SP-17): its tree has the usual path but `Adopt` set, so `Prepare`
checks out `origin/<branch>` (after `ls-remote` proves it exists) instead of branching from the base. A local branch
without a worktree that equals `origin/<branch>` is checked out at the path as is; a diverging one is `ErrBranchExists`.

When another worktree has the branch checked out, `Prepare` returns `*worktree.HeldError` (an `ErrInUse`) naming
that holder (SP-19). The scheduler looks for the task of the project, other than the spawning one, with a run whose
worktree is the holder. Only a `done`, `canceled` or `failed` holder is released: `Worktrees.Release` refuses a dirty tree
(`ErrDirty`) or one whose `HEAD` `origin/<branch>` lacks after a fetch (`ErrUnpushed`), else removes the tree and
deletes the local branch, and `Prepare` runs once more. A live holder keeps its tree, as does a path no task has; the spawn then fails on the original `ErrInUse`, naming
the holder task and its state. A refused release, a git failure
or an unreadable store fails the spawn with that cause.

A queued task that continues a branch never meets a live holder: `branchWait` keeps it from every pick (the ready
queue, the fix lane and the hold-fix slot) while another task of the project that is `running`, `needs_owner` or
`paused` holds its branch (the task's `branch`, a run's branch or its worktree's branch), so an owner replacement on a running task's branch
stays queued and can be named in `task cancel --replacement` (SP-37).

A cancelled task's kept worktree is salvaged before the reaper or a replacement touches it (SP-36):
`salvageCancelled`, on `task_cancelled` before the panes close, stops the last run's live worker and, off the loop,
runs `Salvager.Salvage` (`GitBranchWork.Salvage`: commit the uncommitted work with hooks skipped, push `HEAD` to the
branch without force when it holds commits past `origin/<base>`). The branch is `wip/<task>`, or the replacement's
branch when it continues the run's branch, so SP-19 can release the old tree. While the job runs, `salvaging` keeps
the replacement from dispatch and the reaper from the worktree and the local branch; the scope replacement marks its
replacement at once, before the event is read. On a push, a queued replacement with no branch and no run gets the
pushed branch (`Tx.SetTaskBranch`) and adopts it. A failed push logs `SalvageFailedLog` and frees the replacement; the
reaper then keeps the unpushed tree (SW-9). The mark lives in memory: after a restart mid-push the replacement
starts fresh and the work stays in the kept tree.

The worktree is `<dir>/<repo>-<slug>` on branch `<type>/<slug>`. `<dir>` is the project's `worktree_dir`, else the
checkout's parent. `<slug>` is the task ID without its `<project>-` prefix plus at most four words of the hint (else
the task title), cut at 40 characters. `<type>` is the hint's Conventional Commit type, else `feat`; an analysis
or answer task gets `docs` and `analysis` leads its words. The task ID keeps two slots of one project apart, and the
name is a function of task and hint, so a follow-up run gets the same tree. A task keeps the path its worktree was registered at
(the open `worktree` resource of the task, `treeFor`): every later step (save the work, verify, gate, reaper) uses it, so a
`worktree_dir` reload (`ClassNextRun`) reaches only a task without an open worktree. Tasks of an earlier fanind need no
migration: launch registered their worktree already (SW-10). `Prepare` takes one lock per checkout and
reads `git worktree list --porcelain`: the tree with that branch at that path is reused. A path that has another
branch, a branch checked out elsewhere (`ErrInUse`) or a local branch without a worktree (`ErrBranchExists`) is
refused; else `git fetch origin <base>` and `git worktree add -b <branch> <path> origin/<base>` create both. Any git
failure (dirty or existing path, full disk, no remote) is `ErrGit`. The spec's `Worktree` and `Branch` and the
prompt's `{{WORKTREE}}` and `{{BRANCH}}` name the tree; the worker creates none of its own. An opencode worker keeps
the checkout, since it works in a sandbox clone. `internal/cleanup` removes the tree after the merge (MG-7).

When the start succeeds, the run gets its workspace, tab and pane (`Tx.SetRunWorker`), moves to working, and the
task's `stall` and `worker_timeout` timers are armed.

A failed write, worktree or start ends the run failed, with detail `spawn failed <agent>: <cause>`, and the task failed
(SP-8). A Claude spawn without `Deps.Worktrees` fails closed with `ErrNoWorktrees`. A worker kind whose runtime is not herdr is refused with `ErrWorkerKind`, and so is an opencode task on a
forge that is not GitHub or of a shape other than PR (SP-9). An opencode spec carries kind `opencode` and the
project's base. A started worker that cannot be
recorded is logged as having unknown status and keeps its slot: no second worker is started.

A `git fetch` that fails on the network while preparing the worktree (`runtime.IsNetworkError`: DNS, refused, timed out, unreachable, git's net timeout) ends the run failed (`git network down: ...`) and keeps the task queued behind a `spawn_retry` timer: 60 s doubling, capped at `gate.NetworkBackoffMax`, no stuck budget spent. After `gate.network_outage` the spawn fails as SP-8 with a retryable stuck question, `resume` recommended; other git errors fail at once (SP-32). The outage start is kept in memory, so a restart begins the bound again.

## Timers (WD-1, WD-2, WD-3, WD-5, WD-10, WD-11, FP-6)

The timers are store rows armed on the injected clock, so they survive a restart. The newest sign of work is the
run's start, a `progress` event, an owner answer (`question_answered`), or a runtime `working` event.

- **`stall`**: once `stall_after` has passed without a sign of work, a working run becomes stalled and climbs the
  stall ladder (below). A runtime `stalled` event with reason `quiet` does the same. A `progress` event or a
  `working` event moves it back. A `bg-shell` stall only marks the run. A run that waits on the owner is spared
  (`stall spared: waits on the owner`) and looked at again one `stall_after` later: its last runtime event is a
  dialog with no sign of work after it, or its task has an open question of this run. The answer restarts the
  stall clock (AW-10). A run whose last runtime event is `background` or a `bg-shell` stall waits on its own
  background work. Output that grows is progress: a `background` event with `Grew` (the pane fingerprint changed
  since the last look) is a sign of work like a `working` event. Output that stays silent for `stall_after` climbs
  the ladder as usual, and the stall detail names what was seen (`no heartbeat for <stall_after>; background work
  held it, its pane output did not change for <d>`). A project that waits on a long silent command raises
  its own `stall_after` (AW-29).
  A run is also spared (`stall spared: <signal>`, looked at again one `stall_after` later) while its task holds an
  unexpired lease, or `Deps.Busy` reports `tool call in flight` or `child process using cpu` (AW-33). The
  worker timeout spares it for the same signals. Only the lease signal is live: nothing wires `Busy` yet, so it
  reads none (AW-34); a failed read is an error. Each such spare, and each look that finds a background hold
  still alive, appends one `progress` event (`stall spared: bg`, `stall spared: <signal>`), so the stuck budget,
  WD-13 and the harness progress invariant count it as progress (AW-29).
- **`worker_timeout`**: once `worker_timeout` has passed without a sign of work:
  - a run that has a `done_pr` result (it reported and a nudge sent it back to working) is gated again: the loop
    appends `result_reported` for it, so its PR goes through the gate, never to failed (WD-6);
  - else, while the task has used fewer than `max_runs_per_task` runs, the run is handed over with
    `worker timeout: no heartbeat or result for <d>` (WD-7);
  - else the run ends `timed_out` with that detail and the task fails (then OA-13).
- **When the timeout spares a run**: it logs `worker timeout spared` and looks again one timeout later. It spares
  a run when:
  - the worker is working;
  - the worker is blocked on a dialog;
  - the run or its task holds the project lock;
  - the worker has waited on its own background work (a `background` event or a `bg-shell` stall) for less than
    `BGFooterMax` (180 min), or its output grew inside that time;
  - the worker's status is unknown: no event yet, the runtime is unreachable, or the stream ended without the
    agent being gone. An unknown state never ends a run.
- **Unknown status (WD-11)**: a lost observation (it cannot start, its stream ends with the agent not gone, or the
  runtime is unreachable) is started again after `ObserveBackoffMin` (10 s), doubling up to `ObserveBackoffMax`
  (5 min), for as long as the status is unknown; any runtime event ends the unknown stretch. A status unknown for
  `unknown_status_limit` asks the owner once per stretch (a `tool` question on the run naming the task, the agent
  and the slot, the task `needs_owner`). No run ends on an unreadable status.
- **Stalled loop (WD-13)**: after each dispatch pass, a project that has a ready task, no
  busy slot (runs, pickers and planners count) and no event for that long is raised once: `ready task skipped` is
  logged per task with the dispatcher's reason (`model.Admit`'s `Admission.Reason`, a dispatch hold, else
  "no cause found"), and a `stalled` question (`AskNote`, no task moves) names the cause and a recommendation
  on the oldest ready task. The loop wakes at the due time. A paused or error-held project is skipped. The open
  question dedupes; it closes when a worker runs or nothing is ready. When every skipped task waits behind a holder
  PR whose task has an open owner question (`needs_owner`, stuck, paused), no `stalled` question is asked: the
  loop logs `stall waits on an open owner question` with that question's id, and the project's status line
  (`WhyNothing`) says the holder has an open owner question. An answered "Keep waiting" holds back the next
  `stalled` question while the cause (each skipped task's holder, the holder's open question id and the skip
  reason) is unchanged; a changed cause asks again. The cause key of each project's newest asked question is kept in memory only, so a
  restart forgets it and asks once more. Metrics: `fanin_stalled_projects`, `fanin_stall_alarms_total`.
- **Liveness invariant (WD-14)**: right after dispatch, `model.Evaluate` (a pure function of the project's ready
  tasks, busy count, open PRs, holds, tasks, armed ci-hold timers and whether an owner question is open) gives each
  skipped ready task a `model.Skip`: kind (`active_pr`, `parked_ceiling`, `hold`), class (`self` or `owner`), the
  event that clears it and whether it is live. Ready tasks, nothing busy, no startable task and no live reason is a
  deadlock; `checkLiveness` then logs the skips and raises the `stalled` question at once, without waiting for
  `loop_stall_after`. The vocabulary (`self`/`owner`, the event text) is the one the UI shows as a waiting reason;
  the board puts the class in `reason_class`. A serial wait (CH-58) on a holder that is `paused`, `needs_owner` or
  `failed` is a live owner reason even before the holder's stuck question is asked, since that question is owed
  (OA-51) and its answer clears the wait; the pause and the asynchronous stuck question otherwise leave a window in
  which one paused task raised a deadlock question for every task behind it (WD-32).
- **Blocked lane tasks (WD-27)**: `model.Evaluate` also returns `FixBlocked`, the ready lane tasks that have a lane
  slot and are kept from starting by a stop hold, a full physical slot count (`NoSlot`) or an unreadable holds read
  (`LaneUnreadable`). `liveness` appends `fix_blocked{reason}` and opens one `stalled` question per task and reason
  (deduped in memory per project until the block clears: one project's pass never forgets another's blocked task,
  WD-29) and raises no project deadlock question on top. While the task stays blocked, `closeStalls` (the
  `liveness` and `loop_stall_after` passes, which close a busy project's `stalled` questions with "the project moved
  on") leaves its question open; a `no_slot` task starts on the pass that a freed slot's event wakes, with no retry. `fix_queued{source}` is
  appended once for each task that joins the lane and `fix_admitted` when a lane task starts. An active PR with a red
  gate, no working run and no driven lane task is not a live reason.
- **`worker_max_wall` (WD-5)**: the `worker_timeout` timer looks again at `worker_max_wall` after the run's start
  at the latest. A run past it whose worker is working, or that shows a sign of work while no other spare holds,
  is handed over ([handover](handover.md)) with `wall time spent: running for <d>, limit <max>`, or its task is
  paused once it has used `max_runs_per_task` runs. A dialog, a held lock, own background work or an unknown
  status still spares it; a run without a sign of work for `worker_timeout` still times out.
- **When a result arrives**: on `result_reported` the run moves to reported and both timers are disarmed. The
  slot stays held until the task leaves running.
- **`state_budget` (WD-28)**: one timer per open task bounds how long it sits in one phase of its state without
  progress, per the project's `budgets.state`. `phaseOf` (`internal/sched/state_budget.go`, a pure function of the
  stored facts) decides the phase and since when it ran without progress:

  | Phase | Task | Since (the newest of) | Budget key, default |
  |---|---|---|---|
  | `reported` | running, latest run `reported` | `state_since`, `result_reported` | `reported`, 2m |
  | `gate_read` | gating, no verdict at or after `since`, no CI wait timer, no kept pending gate state and no stored reading with running checks | `state_since`, `gate_retried`, the stored reading's change | `gate_read`, 2m |
  | `review_start` | gating, the current verdict is red only for `no review for head` | the verdict, `review_failed`, `review_timed_out` | `review_start`, 10m |
  | `ci_backlog` | gating, the stored reading's CI runs and is a runner backlog: open check runs wait for a runner and none runs | `state_since`, the reading's `queued_since` | `ci_backlog`, 8h |
  | `ci_pending` | gating, a `gate_wait`, `gate_poll` or `gate_settle` timer armed, the gate turn keeps a pending wait while it reads again, or the stored reading's CI runs | `state_since`, `gate_retried`, the current verdict, the stored reading's change | `ci_pending`, 2h |
  | `queued_blocked` | queued, recorded wait `predecessor` (its first open `after` task not live), `active_pr` or `parked_ceiling` | `state_since`, `queue_waiting`, `task_released`, `task_edited`, the `state_since` of that `after` task | `queued_blocked`, 24h |
  | `owner_wait` | `needs_owner` or `paused`, newest `task_state` not retryable | `state_since`, `question_answered` | `owner_reminder`, 24h |

  The stored reading is the task's `task_gate` record (GH-84) when its `read_at` is not before the task's
  `state_since`; an older one belongs to an earlier gating stay and is left out, as is an unreadable one. Its
  `read_at` moves only when the reading says something new, so a check that starts, finishes or restarts on a new
  head (a base update pulled into the branch) is progress for `gate_read` and `ci_pending`, and a read that says the
  same is none. A stored reading with running checks is a CI wait even between two gate turns with no wait timer and
  no kept gate state, so it never counts as a `gate_read` stall (WD-33). The reading counts the open checks by phase:
  `queued` the check runs that wait for a runner (forge `Queued`), `running` the others, a commit status included; an
  unposted required check is neither. `queued > 0` with `running == 0` is a runner backlog: `noteReading` sets
  `queued_since` to its first read and keeps it while the backlog holds on the same head, the `ci_backlog` phase
  counts from it and `ci_pending` does not run out meanwhile. The gate view then reads `CI on <head> waits for
  runners since HH:MM UTC: <checks> queued, <green> of <total> green.`; status, overview and the web UI show that
  sentence, and the API's `gate.ci` object gains no field for it. A reading change appends no event of its own,
  so `noteReading` arms the task's budget again after each write. The `ci_backlog` question words the phase as a
  runner backlog and recommends `Wait` (the run is queued, not stuck; a re-run only adds to the queue) with `Act`
  (add runners or cancel other queued runs) second; every other phase keeps `Act` then `Acknowledged`.

  A gating task whose current verdict is green and ready (the go wait) or that holds a merge, pre-go, verify or
  review lease has no budget: its age is `fanin_task_state_age_seconds` (fanin-536) only. Every other state has
  none either.

  A queued task whose first `after` task that is not done is live (queued, running, gating, post_merge,
  needs_owner or paused) waits as planned and has no budget: that task carries its own budget or owner question,
  so a chain of waiters behind a running task asks nothing, and a chain whose head stalls asks once, for the head
  (fanin-1008). An `after` task that is backlog, failed, canceled or unknown drives nothing: the first waiter behind
  it is the head of the stuck chain and its `queued_blocked` counts from that task's `state_since`; the waiters
  behind the head wait on a queued task and ask nothing. A `task_state` event therefore also arms the budget of
  every queued task of the project that names the task in `after`, since its wait kind stays `predecessor`. The timer is armed after the event handlers of `task_created`, `task_state`, `result_reported`,
  `gate_verdict`, `gate_retried`, the review ends, `queue_waiting`, `task_released`, `task_edited`,
  `question_answered`, `owner_go` and `task_resumed`, and at start for every open task; a timer already due at
  the same time stays, so a restart keeps each deadline. `reconciled` never arms it. A phase change without an
  event (a gate wait armed after a pending read) is found when the timer fires: the loop decides the phase again
  and, not yet due, arms the new end. Past it, in one transaction, it disarms the timer, appends `budget_exceeded`
  (`phase`, `budget_s`, `since`) and asks one `budget` question (`AskNoteWith`, no task moves; options `Act` with
  the phase's command, recommended, and `Acknowledged`); the counter `fanin_state_budget_exceeded_total{phase}`
  counts it. No phase recommends a resume: none changed the task's input. An `owner_wait`, or a daemon without an
  owner channel, gets a note (`notified`) instead. A `budget_exceeded` of the same phase and `since` keeps the
  budget off, so neither a later firing nor a restart asks again; a `queued_blocked` one keeps it off for the whole
  queued stay, so a new wait kind (`queue_waiting`) neither re-asks an acknowledged question nor closes an open one;
  only a new `state_since`, `task_released` or `task_edited` starts a new stay that may ask again; once the task makes progress, the open budget
  question closes (`the task moved on`). An arm that cannot read the store is logged and owed: the applied event
  stands and the next timer pass arms it; failing there holds the project like any timer error.

## Owner dialogs (AW-9, WA-3, OA-1 to OA-3)

`Deps.Owner` is the owner channel (`sched.Questions`; fanind passes its `*owner.Service`). Without it a dialog is
only watched, and the timeout spares it.

- **Dialog (AW-9).** A runtime `dialog` event with options becomes `Owner.AskDialog`: an owner question of kind
  `dialog` on the run, the task in `needs_owner`, and one note. The same dialog again (a re-read, a restart) asks
  nothing new. A dialog without options (`unreadable`) or one the question model refuses gets no question: the owner
  gets the note `<agent> shows a dialog fanin cannot answer (dialog: …); answer it in the pane` and the task stays
  running.
- **Pane answer (WA-3).** An `answered_in_pane` event moves a stalled run back like `working` and calls
  `Owner.AnsweredInPane`, which closes the run's open questions. A `result_reported` does the same before the
  result is read: the worker got past its dialog before the observer saw the answer.
- **Retry.** A failed hand-off to the owner channel stays owed on the watch and the step fails; the next step after
  `RetryAfter` hands it over again.
- **Delivery (OA-1 to OA-3).** `sched.OwnerDelivery` is the `owner.Deliverer`: a dialog option is pressed as its
  number with `WorkerRuntime.Press`, a free-text answer goes in with `WorkerRuntime.Prompt`. A free-text dialog
  option (OA-21) is pressed, then its text goes in with `WorkerRuntime.Type`, because the worker is still blocked
  in the dialog and refuses a prompt. A question without a run, an ended run or a run without an agent is
  `sched.ErrNoWorker`; a refused key, text or prompt is the runtime's error. Either way the owner channel records nothing.

## Nudge ladder (AW-10, AW-11, AW-13)

The ladder counts its steps on the run (`Budget.Stalls`, `FooterWaits`, `ContinueNudges`, `SecureNudges`, through
`Tx.SetRunCounts`, which writes only those counts and leaves the token columns to the usage reports), so a
restart keeps them. Every nudge is an embedded template (`nudge-stall`, `nudge-continue`,
`nudge-secure`). It is recorded as `worker_nudged` with the template name, then sent with
`WorkerRuntime.Prompt`. A nudge that cannot be delivered ends the run and the task `failed` with
`nudge to <agent> failed: <cause>`, and nothing is awaited after it (AW-13). When the cause is
`ErrTerminalGone` the task is queued again with a `task_resumed` event instead, and a new run continues it (HC-21).
When the cause is `ErrUnreachable` or `ErrPromptRefused` (not a gone terminal) the failed task also arms an
`auto_resume` timer 30 minutes out, stored so a restart keeps it. It queues the task again, still `failed`, with an
`auto_resumed` event naming the cause, once per task: a second such failure asks the owner as before. Other causes
(a spent budget, a spawn failure, an identity block) arm none (AW-50).
Any message the runtime reports unsent (`ErrNotSubmitted`) gets one more Enter, never a second send (AW-45).
An idle or stalled worker whose tail shows fanin's text left in the input box gets one Enter per watch and keeps
its run before any ladder step; a failed Enter or text still there takes the ladder (AW-44). The runtime's
`Unsent` flag or a paste placeholder in the tail says so (AW-48). A worker that stopped without a result and is
blocked anyway with unsent input (`message not submitted`) records `resume` on its `task_state`, so the owner
question recommends resume, never cancel (AW-48).

- **Stall (AW-10).** The first stall of a run gets one `nudge-stall` (`StallNudges`). The next stall hands the run
  over to a fresh run ([handover](handover.md)), or moves the task to `needs_owner` once it has used
  `max_runs_per_task` runs. A runtime stall of reason `unacknowledged` (the worker sent no beat after a message
  and its re-send, AW-62) climbs the same ladder; its run attr is `unacknowledged` and the handover reason starts
  `message not acknowledged`. A stall of reason `paste-broken` (fanin's text only partly in the box, AW-63), and a
  nudge whose `Prompt` answers `ErrPasteBroken`, mark the run stalled (`paste_broken`) and hand it over at once,
  with no `nudge-stall` and no Enter: more text pasted onto half a paste only adds to it. That reason starts
  `paste not collapsed`.
- **Silent stop (AW-11).** A runtime `idle` event on a live, unreported run climbs this ladder:
  1. The idle carries `BGFooter`, so a background footer outlasted the adapter's hold: wait again, up to
     `MaxFooterWaits` (3) times. Each wait arms an `await` timer `FooterWait` later: `stall_after / 4`, so every
     wait fits into one `stall_after`. When it fires and the worker is still idle, the ladder climbs again.
  2. One `nudge-continue`.
  3. A scan of the run's unpushed commits (`Deps.Unpushed`, AW-12). Commits found, or a scan that fails or
     lacks the branch (fail closed), get one `nudge-secure` (`nudge-secure-pr` on a PR task: push and carry on, GH-19). A `pushed` report
     after it sends a PR task one `nudge-secured` and keeps it working, without using `nudge-pushed`.
  4. The task moves to `needs_owner` with `blocked <agent>: no status; unpushed: <commits|none|unknown>; tail:
     <last words>`. Its timers are disarmed, and the pane stays open.
     The question recommends `resume` when the task has a PR, commits are unpushed or unknown, or the tail shows unsent
     input, else `cancel` (AW-49).
  5. Stall auto-resume (AW-60). Before step 4 asks, a block that would recommend `resume` for `no status` (not
     unsent input) is resumed by fanind once instead: the run ends canceled, its pane closes, the task is queued with
     `auto-resumed after a stall: <the step 4 detail>` and `auto_resumed` (`kind=stall`), and the next run continues
     the branch like an owner's resume. It needs an intact run: a pane, an unpushed scan that read the branch, and a
     worktree whose `HEAD` is the run's branch (`TreeHeads`, an optional part of `Deps.Branches`; none, or an error,
     fails closed). Step 4 asks as before on a second stall auto-resume of the task, after any rolled-over run, at
     `max_runs_per_task` runs, and while a Claude usage-limit backoff is active.

  A run that ends without `fanin_report` or `result.json` takes the same path: its worker goes idle unreported.
- **Stored result (AW-57).** A live run can hold a result no `result_reported` event delivered: a fix round keeps
  the first `done_pr`, and the worker's repeat is `unchanged` (WD-18). Before step 1 the idle path re-reads the run; a `working` or `stalled` run with a stored `done_pr` is taken as reported
  (`reported`, then the PR gate) and gets no nudge. On start, a `needs_owner` task blocked as `no status` whose live
  latest run holds a `done_pr` goes back to `running` (`result stored, gated: #<pr>`), its stuck question is closed
  and the result is gated.
- **Tail (AW-12, SQ-41).** Each `idle` or quiet `stalled` event, and a quota hold, writes its `Tail` to `tail.txt`
  in the run directory (`keepTail` over `runtail.Write`), never to the store; a failed write logs
  `sched: cannot keep the pane tail` and the step goes on (SQ-42). Every decision on a live event reads the event's
  own `Tail` (the unsent-input check, the quota notice); only the restart recovery of GH-70, which has no event, and
  the last words of a handover reason read the file. The last words are logged. `GitUnpushed` runs `git -C <path> log refs/heads/<branch> --not --remotes` through the
  runner, so the scan covers only this run's branch. The branch is stored from the run's first report that names
  one (`Tx.SetRunBranch`).

## Model quota (GH-64 to GH-70)

The Claude subscription's usage limit is waited out like a forge rate limit: no question, no counted step, and the
runs it stopped carry on by themselves after the reset.

- **Detection (GH-64).** `quota.Find` looks for the notice (`5-hour limit reached ∙ resets 3pm`, `weekly limit
  reached`, `usage limit reached`, `Claude AI usage limit reached|<epoch>`) in the last `quota.NoticeLines` (12)
  non-empty lines; a notice further up the scrollback is history. The herdr and hc adapters set `RunEvent.Quota` on
  `idle` and `stalled` events; `headless.Run` wraps `quota.ErrLimited` (`*quota.LimitedError`) when the failed
  `claude -p` output shows it, so review, verify and arbiter runs report it. `quota.Until` reads the reset: the
  epoch, else the next such clock time (an optional weekday, `am`/`pm`, a `(Zone/Name)`, else the clock's zone),
  else `quota.DefaultWait` (15 min), bounded to `quota.MinWait` (1 min) and `quota.MaxWait` (5 h); a longer limit
  is probed again at the cap.
- **Backoff (GH-65, GH-66).** One daemon-wide `quota.Backoff` per kind (`claude`; fanind has one account) lives in
  `Deps.Quota` and is extended, never shortened. While it lasts: `dispatch` fills no slot in any project (the picker
  is Claude too), the loop-stall watch raises nothing, `review`, `verify` and `arbitrate` arm a re-gate at the reset
  instead of starting, and every `idle`, quiet `stalled`, stall-timer or timeout-timer step of a live run holds the
  run instead of judging it. A run is held in memory (`quotaHolds`): its tail is stored, a `quota_resume` timer is
  armed at the reset, its `stall`, `worker_timeout` and `await` timers that fall due move past the reset
  (`sched: timer held on the model quota`), and the held time is added to its `worker_max_wall`. No ladder count,
  stall, fix round, review or verify attempt and no run of `max_runs_per_task` is spent. A nudge due meanwhile
  (`nudgeWith`) is kept and sent, and counted, at the reset in place of the resume nudge. An `idle` without the
  notice while no backoff lasts takes the silent-stop ladder unchanged; a reported run or one with a stored result
  is left to the gate (AW-57).
- **Reset (GH-67).** `quota_resume` re-arms itself while an extended backoff lasts. Then it restarts the run's stall
  window (activity now, fresh `stall` and `worker_timeout` timers) and sends the owed nudge or `nudge-quota-resumed`
  (`worker_nudged` kind `quota`). The loop wakes at the reset and fills slots again. A run that shows the notice
  again extends the backoff and is held again.
- **Agents (GH-68).** A review, verify or arbiter run that fails with `quota.ErrLimited` extends the backoff and
  arms the re-gate at the reset; it counts toward no `ReviewAttempts` or `VerifyAttempts` and an escalated arbiter
  run asks no owner.
- **Visibility (GH-69).** Each hold or deferral appends `model_quota_limited` (observation) with `claude quota
  exhausted until HH:MM UTC`. A backoff that opens while none lasts and more than `quota.EpisodeGap` (30 min) after
  the last notified reset sends one owner note (key `quota:claude`, not a question) and counts
  `fanin_model_quota_limited_total`. `Snapshot.model_limits` lists the lasting backoffs; `fanin status` and `fanin
  overview` print `claude quota exhausted until HH:MM UTC`.
- **Restart (GH-70).** The backoff and the holds are in memory; the pane re-shows the notice on the first
  observation. On start a `needs_owner` task blocked as `no status` whose live latest run has no stored `done_pr`
  but a tail with the notice goes back to `running` (`usage limit, held until the reset`), its stuck question
  closes and the run is held until the reset.

## Quota-aware dispatch (QD-1 to QD-9)

The backoff above reacts once a limit is hit; this gate acts before a run starts. It applies to a task whose worker
kind has a `usage` block; any other kind starts as before (QD-9).
- **Reading (QD-2).** `Deps.Usage` (`UsageReader`; fanind wires `CommandUsage`, the kind's `usage.command` through
  `runtime.Runner` with `quota.ReadTimeout`) returns a `quota.Reading`. The read runs off the loop and posts its answer;
  a reading serves for `quota.ReadEvery` (1 min). A failed command, bad output, a missing `five_hour` or `weekly`
  window, a `used_pct` outside 0 to 100 or a missing reset is `quota.ErrUsageUnknown`. While a read runs, the task is
  skipped without an event.
- **Gate (QD-3 to QD-5).** In `fill`, after the next task is chosen and before the pick, `quotaGate` takes the task's
  kind and the model `chooseModel` gives without a pick. The need is `Store.NeedTokens` (median billable tokens of the
  worker phases of the finished runs of project, shape and model, once `quota.MinNeedRuns` exist), else
  `usage.need_tokens`. `Reading.Short` compares it with each window that applies to the model: runway is
  `(100 - used_pct)%` of `five_hour_tokens` or `weekly_tokens`; of several short windows the latest reset wins. An
  unknown reading waits `usage.recheck` from the read. A short or unknown runway is a planned wait in memory
  (`quotaPlan.waits`): one `model_quota_planned` event (observation) per new reason, the queue wait kind `model_quota`
  (planned; `fanin why` shows `timer`), no state change, no run, no count. `nextTask` and the fix-lane pickers skip the
  task until the wait ends; the loop wakes then (`nextQuotaWake`), and the loop-stall watch raises nothing for the
  project meanwhile.
- **Fallback (QD-6, QD-7).** A short or unknown runway walks the project's `quota_fallback` in order, skipping the
  task's own kind and model. The first candidate whose own runway covers its need is taken: `model_quota_fallback`
  names the move, and `spec` starts the run with that kind and model (rule `RuleQuotaFallback`, stored as the task's
  model choice). A candidate kind without `usage` is not gated; an unknown or short one is skipped. Without a list
  nothing else is taken.
- **Warning (QD-8).** Each window of a reading at or past `usage.warn_pct` appends `model_quota_warning`, counts
  `fanin_model_quota_warning_total` and sends one owner note (key `quota-warn:<kind>:<window>:<model>`), once per
  window reset.
- **Restart.** Readings, waits and warnings are in memory; after a restart the first dispatch reads again.

## Budgets (C-BUDGET)

Each queued budget check (UI-R09) tests the run's budget against the project's `budgets`. A Claude worker's status line
sends the tokens and the context share through `report.Service.Usage` ([worker contract](worker-contract.md#usage),
AW-14):

- `max_tokens_per_run`, on billable-weighted tokens (AW-38);
- `rollover_pct` of the context;
- `fix_rounds_per_run`.

Next to the fixed cap, a measured budget warns (AW-61): the median billable tokens of the finished runs of the run's
project, shape and model (the ledger median of QD-3, `Store.NeedTokens`) once `model.MinBudgetSamples` (5) exist. A run
reaching 3x or 6x of it appends `token_over_budget` (attrs `level`, `median`, `tokens`) and counts
`fanin_token_over_budget_total{level}`, once per run and level; the median is read at every check. The newest event
shows as `budget.over_budget` and `budget.token_median` in the snapshot and in `fanin status`. It never stops a run.

A spent budget on a live latest run hands the run over. A run that is gating returns its task to running. Once
the task has used `max_runs_per_task` runs, it moves to `paused` with `paused <agent>: <reason>; <n> of <m> runs
used` instead (past the limit: `<m> of <m> runs used, <k> extra granted by the owner`, AW-53); its work is saved
and pushed after the stop and the stuck question offers `open pr` (AW-51, AW-52). A full context alone first compacts a Claude run in place (AW-37). The format, the saved work and
the fallbacks are in the [handover spec](handover.md).

A run that has reported (`reported`) is not checked: its result is in and goes through its shape's rules, so a
`done_pr` is gated, never paused or handed over. Its budget counts again once a nudge sends it back to working
(AW-15).

Every pause ends the task's run: in the transaction that moves the task to `paused`, its open run ends `canceled`
with the `paused …` detail and its timers disarm. The loop then closes the worker's pane (`Runtime.Stop`; a
failure logs that it must be closed by hand), so the slot is free at once (AW-16). This holds for a spent budget,
the wall limit, spent review nudges and a second conflict.

## Analysis tasks (FP-3, GH-11, GH-12)

An analysis task (`fanin task add --analyze`) ends by the result its run reports:

- `issue`: the run ends succeeded, the task `done` with `analysis needs-owner <issue url>` (`#<n>` without a
  URL), and the pane is closed. A pane that cannot be closed is logged with `close it by hand`.
- `nothing`: the same, with `idle: <text>`.
- `blocked`: the policy of its reason (see Blocked reasons below).
- `done_pr`: the task moves to `gating` with `gating #<n>` and the PR's gate is read (`gate.Watcher`). Its
  `gate_retry`, `gate_wait`, `gate_settle` and `gate_poll` timers read it again. A green PR records a
  `gate_verdict` of `ready #<n>: GREEN <title>; <note>`, where the note says whether it changes more than docs
  (`gate.DocsOnly`, unreadable files count as code). The task stays gating for the owner's go, which merges it
  (see Merge). A red PR goes to the owner as blocked; an unreadable gate as `ERROR #<n>: <cause>`.
- Any other kind (`done`, `pushed`) goes to the owner as blocked: an analysis ends with one of the four above.

### Planned and stuck waits (BR-9, BR-10)

Each wait kind (`model.WaitKind`) has one class in `model.waitKindClass`: `planned` (active PR with a driver, slots busy,
fix lane, open predecessor) or `stuck` (parked ceiling, paused project, hold, owner question, duplicate, an active PR
nothing drives, a predecessor that is canceled, failed, parked or itself stuck). The board sets `wait_kind` and
`wait_on` on each blocked task; a table test fails on a kind without a class.

### Blocked reasons (BR-1 to BR-8)

`fanind` applies the policy of the reported class, in Go (`sched.blocked`); the worker only names it:

- Predecessor not on main (BR-8): a blocked result whose text holds `predecessor not on main`, while the task's text
  or the report names a still open task of the project (`model.NamedPredecessors`), asks no question: the run ends
  canceled and the task is queued again with an `after` edge on it (`task_resumed`: `parked after <id>: <text>`).
- `needs_decision`, `needs_secret` (and a stored result without a reason): the task moves to `needs_owner` with
  `blocked <agent>: <text>` and the owner gets the stuck question, or a note without an owner channel
  (`Deps.Notify`; `notified` or `notify_failed` is recorded). The pane stays open. These are the only classes
  that ask the owner to decide.
- `env_broken`: the task is paused with `paused <agent>: env_broken: <text>`, the run ends canceled and its pane
  is closed. Like every stopped task it gets the OA-13 stuck question (resume, cancel), no decision question.
- `env_broken` in a daemon restart (BR-7): when fanind recorded a `drain_started` at or after the run's start, the
  first such block of a task is not paused: the run ends canceled and the task is queued again with a
  `task_resumed` event (`resumed: env_broken during a daemon restart: ...`). The second pauses as above.
- `verify_red_outside_diff` naming a path git does not track in the run's worktree (`TrackedFiles.Tracked`,
  `git ls-files`; a file fanin or the machine put there, VF-57): no suspect test and no fix task. The path is named as
  fanin's own file in the log and the nudge; a PR task is nudged once (`nudge-verify-red`), a repeat pauses it with
  `paused <agent>: red path is untracked, fanin's own file, not a project test: <path>: <text>`.
- `verify_red_outside_diff`: the test's key (`model.SuspectKey`, the path without `:<line>`) is recorded in
  `suspect_tests` (event `suspect_test`). When it is the `SuspectRepeats` (2) naming since the test's last fix
  task and no fix task of it is live, one fix task is queued: shape PR, priority high, title
  `fix(test): red outside the diff: <key>`, the prompt names the reporting tasks, carries the timing rule (`SuspectFixGuide`, QL-40) and says a go test timeout's hung test is the one under `running tests:`, not the goroutines parked in `t.Parallel()`. A PR task with fewer than
  Exception (BR-11): when another open task of the project (queued, running, gating or paused) names the key in
  its title or text, no fix task is queued. The reporting task waits on the key (`suspect_wait`) and a
  `suspect_test` event with the detail `no fix task queued: open task <id> already names <key>` is recorded; that
  task is the key's `fix_task`, so the waiter resumes when it merges (BR-6). A done or canceled task does not count.
  `VerifyRedNudges` (1) `nudge-verify-red` goes back to `working` with its stall and timeout timers and gets
  `nudge-verify-red` (finish, open the PR, the forge CI decides). The next such report of the task, or one from
  an analysis task, pauses it with `paused <agent>: verify red outside the diff: <key>: <text>` and records
  that it waits on the key (`suspect_waits`, event `suspect_wait`, BR-6).
  When a task merges that is the `fix_task` of a key, each task still waiting on the key and still `paused` is
  queued again (`task_resumed` with `resumed: fix task <id> merged, <key> was red outside the diff`) and every wait
  on the key is dropped, so a second merge resumes nothing. A waiter the owner moved on is only forgotten. fanind
  does not read main's checks: the new run's own verify decides, and a still red key pauses it again (BR-5).

### Parked on a ci hold (SCENARIOS GH-49, GH-50)

`redPR` asks `parkOnHold` before any nudge. When the RED has cause `ci` alone, the project has an active ci hold whose
fix task is another task, and every failed check is one the hold's reason names (`fix red CI on <base>: <checks>`),
the PR is red only on the base. When the hold's fix task has suspect tests and the PR's failed-step digest names a
test outside them, the red is the PR's own and the normal fix round runs; an unreadable log names no test. Otherwise
`holdPark` records, per check, a suspect test `check:<name>` fixed by the hold's fix task and a suspect wait, and
pauses the task with `parked on ci hold <id> until fix <task> merges or the base is green: red only on <checks>`.
Its timers disarm; the run stays `reported` and the worker stays open, so the park spends no budget.
No stuck question is asked about such a task (GH-72): the hold names its lift. Nor is the parked (stuck fix lane)
question asked about such a fix-lane task while the hold's fix task is queued, running or gating (GH-82); without a
live fix task it is asked as before. `fanin hold fix <id> <task>` moves the
waits to the new fix task and rewrites the parked message to name it (GH-73).

When the hold is lifted (`hold_lifted`, by the fix merge or a green base) or its fix task merges, `resumeFixWaiters`
drops every wait on the fix's keys and moves each still paused waiter on once: a waiter whose latest run reported
`done_pr` and whose worker is still watched goes back to `running` with `gate_retried` on that run, so `finishPR`
reads the head, tidies it (a catch-up of the base) and gates it again; any other is queued with `task_resumed`
(`the ci hold is gone and its worker too: queued again`) and continues on a new run.

Without `Deps.Gates` the verdict is `ready #<n>: gate unread, no forge reader; check the PR before the go`.

The verdict lines in this spec are `GateVerdict.Line()`: the event detail is the structured record of
[gate](gate.md#verdict-record-scenarios-ui-11) (UI-11), with the gate's forge kind, repo, head and reviewer.

## Plan tasks (PL-2 to PL-4)

A plan task (`fanin task add --plan`) runs no worker. `begin` runs `Deps.Planner` in the background on the task's
slot. A valid plan is stored and asked as an owner question of kind `plan`, and the task waits in `needs_owner`. Once
answered it is queued again: `approve` queues the revision's tasks and ends it done, `drop` ends it done, and any
other text runs the planner for the next revision. A bad plan, a refused plan task, or a nil `Deps.Planner` or
`Deps.Owner` ends it failed with `plan failed: …` and a note. A plan run that ends in error once a stop is seen is no plan failure: the drain waits for the run within `drain_timeout`, and the task stays queued with a `plan_requeued` event, so the next start runs the same revision again (PL-6); a refused event write fails the task as above. Details in the [plan spec](plan.md).

## PR tasks (GH-7 to GH-16, GT-7, GT-8, OC-7, OC-8, CF-1 to CF-3)

A PR task (the default shape) ends by the result its run reports. `issue`, `nothing` and `blocked` end it as an
analysis does; any other kind but `done_pr` goes to the owner as blocked (`reported <kind> without a PR`). A
`nothing` whose reason names none of the task's subject words (an owner task's title without `follow-up: `, else
the picked hint; words of 4 letters or more, generic ones aside) still ends the task idle, but logs a warning and a
`nothing_off_topic` event naming the subject (OC-46). A
`pushed` report from a worker that opens its own PR (the `worker` template) is nudged first (GH-16): while the task
has had fewer than `PushedNudges` (1) `nudge-pushed`, the run goes back to `working` with its stall and timeout
timers armed and gets `nudge-pushed` (open the PR, report `done_pr`); the next `pushed` goes to the owner.

On `done_pr` the PR is read once (the head check, GH-14). It goes to the owner as blocked, never gated, when:

- it heads the base branch, or no branch: `#<n> heads the base branch <base>; push a feature branch …`;
- the task names a `pr` or `branch` and the PR is another or heads another (GH-15): `#<n> is not the task's PR
  #<pr>`, `#<n> heads <head>, not the task's branch <branch>`;
- another live task's latest run has that branch or reported that PR: `#<n> is claimed by task <id>`.

The GH-15 case with an unclaimed head asks the owner instead (GH-64): the `task_state` carries `adopt_branch` and
`adopt_pr`, and the `stuck` question offers `adopt branch <head>` (sets the task's branch and PR and the run's branch,
appends `gate_retried`), `close PR, keep branch` (resume; the owner closes the PR on the forge) and `cancel`, never
`retry gate`; `AutoAnswer` refuses it.

A run takes the PR's head as its branch, even when the worker opened the PR from a branch other than the one it was
given (GH-31); the task then continues on that branch, so the next worktree is prepared on it (SP-17), unless it already
names one. `Deps.Hygiene` then repairs the PR's title and a behind base
(PH-1 to PH-13, see [gate](gate.md#pr-hygiene-scenarios-ph-1-to-ph-13)) and reads the PR again when it changed;
a repair that fails goes to the owner as `PR hygiene #<n>: …` and never gates. `Deps.Scopes` then posts `fanin/scope` on the head from the task's
`allowed_paths` (SC-2, see [gate](gate.md#task-scope-scenarios-sc-1-sc-2)); the read's checks take its result, so
a file outside the scope is RED, CI. A scope that cannot be posted goes to the owner as
`ERROR #<n>: fanin/scope not posted: …` and never gates. The gate then starts from that same read and runs on its timers as for
an analysis. A final answer decides:

| Verdict | Then |
|---|---|
| GitHub `GREEN` | `green #<n>: GREEN <title> (auto)` and the merge starts without the owner |
| Gitea `GREEN docs` | the same with `(docs-only, auto)` |
| Gitea `GREEN code` | `ready #<n>: …; changes more than docs, the owner's go merges` |
| Gitea `NOCI` | `ready #<n>: …; no CI, the owner's go merges` |
| opencode `GREEN` | auto with `(opencode, auto)`; with `oc_merge: manual` ready with `oc_merge manual, …` |
| RED, CI, only on the checks of an active ci hold | parked on the hold before any nudge (`parkOnHold`, GH-49): no nudge, no fix round, no diagnosis; see Parked on a ci hold |
| RED, CI | `nudge-fix` with the digest (≤ 4 KB, GH-21) of the failed CI log from `Deps.FailLog`; its failing tests also go to the suspect-test table, each first read on the base head through `Deps.MainTests` (`CIMainTests`: green checks or a failed log that does not name it mean it passes; a pass skips the table and the fix task, prefixes the digest with a passes-on-main note and logs a `suspect_test` event with the head; an unreadable result queues as before and is warned about, GH-58), and a suspect fix task's prompt carries the same digest; a CI red whose test passed on main or on an earlier green head of a PR whose diff matches no `source_paths` is nondeterministic: it queues the fix task, pauses the PR on it and sends no nudge (TR-11); a go test timeout (GH-38) puts the hung tests in the digest's headline; the findings of its lint job (≤ `fix_lint_lines`, deduplicated by rule and message) follow with the instruction to fix them as their messages say, and a log fanind cannot read leaves the nudge as it was (GH-71); the fix round counts against `fix_rounds_per_run` |
| RED, conflict | one `nudge-conflict`, from the same fix budget; a further conflict is read again first: one that is gone, or a branch that already holds the base head, is gated again after `ReviewRepoll` (CF-5, CF-6), a confirmed one nudges again, never a pause for the owner (CF-2) |
| RED, no verify | fanin's verify of the head in the background (`LeaseVerify`, see verify.md), up to `VerifyAttempts` failed runs per head (a held project verify lock waits and counts none, VF-51); without `Deps.Verifier`, as RED (VF-10, VF-30) |
| RED, verify | `nudge-verify` with the findings and the evidence directory, from the fix budget; a `skill_broken` run nudges nobody: one maintenance task, the owner asked once (VF-11, VF-12) |
| RED, no review | fanin's review of the head (see Review run); without `Deps.Reviewer`, as RED, review |
| RED, review | `nudge-review` with the newest review comment's text (whole, Blockers first, then Findings, from `Deps.ReviewText`; the gate's reasons when it is unreadable), up to 3 per run (`review_nudges`, not the fix budget); the next pauses the task, its detail listing the open blockers |
| RED, closed or timed out | blocked to the owner |
| RED, unposted | broken gate: the project stops (see Broken gate) |
| RED, behind | `nudge-fix` whose hint asks to merge the base and push, from the fix budget; no hold (GH-59) |
| RED, never started | blocked to the owner for this PR only, like a timeout: `needs_owner`, no hold, the project's other tasks go on (GH-59) |
| RED, forge outage | merges of the project held until the forge reports operational (see Forge CI outage) |

Auto-merge is the default (MG-13): a project merges on GREEN without the owner. GREEN already means CI, a ready review
newer than the head and no guard loosening (QL-6); the verify stage joins it once enabled (VF-10). A Gitea project
with `quality.mirror` gets plain `GREEN` from the mirror run on its head (GT-11), so it takes the GitHub row;
without `quality.mirror` the Gitea rows `GREEN code` and `NOCI` stay ready for the go. The owner's go stays for
three cases: a release PR (`IsReleaseBranch`: the run's head branch matches `release-please--branches--*` or `merge.release_branches`, never the title; the verdict
reads `ready #<n>: …; release PR, the owner's go merges`, also under `merge.auto_paths`), a guard loosening (RED,
cause `owner`) and a project with `merge.policy: go`.

Under `merge.policy: go` (MG-12) every verdict that the table merges on its own becomes `ready #<n>: <result>;
merge.policy go, the owner's go merges` instead, with the pre-go check run first. With `merge.auto_paths` set,
the gate also reads the PR's changed files: when all match, the PR merges with `(merge.auto_paths, auto)`; an
unreadable list goes to the owner as `file list #<n>: <error>` and never merges. The loop keeps the head of each
ready verdict under `go` (`gate.Result.Head`), and the owner's go is bound to it.

A green PR that delivers a mockup never merges before a human approves it (MG-13). A run delivers one when its result
text names a `.html` path or its task is labelled `design` (`MockupLabel`). `gatedPR` then moves the task to
`needs_owner` with a `mockup` question `approve mockup <path>?` and disarms its timers, and merges nothing; tasks
queued `--after` it stay blocked. The approval is the answered `approve` of a `mockup` question bound to the run:
the owner's `approve` gates the PR again and the merge rules above apply. `request changes` prompts the same run's
worker with the owner's text; its next result asks again. `reject` cancels the task.

A RED with more than one cause (`gate.Result.Also`: a conflict, failed checks, a review that is not ready) gets
one nudge (GH-17): the nudge of its first cause, as in the table, with every reason as `HINT`, the review comment's
text when a review is among them and the failed CI log's digest when CI is. It counts as one fix round against
`fix_rounds_per_run` and uses up no review nudge; a conflict among them still uses the task's conflict nudge.

The gate names the cause of a RED (`gate.Result.Cause`). A nudge moves the run back to `working` and the task to
`running` with the verdict as detail, arms the stall and timeout timers again and sends the gate's reasons as
`HINT`. A fix round past `fix_rounds_per_run` hands the run over, or pauses the task once `max_runs_per_task` runs
are used (see Budgets). With an `effort_ladder` on the worker kind, the run's first red first sends `/effort <ladder[1]>`
to the warm session (a `worker_nudged` event `kind=effort`, ledger label `fix-N/<level>`, AW-58); a red after that hands the run
over at once. A paused review reads `paused <agent>: #<n> RED <reasons>; review nudges
spent: 3 of 3`; a conflict pauses only through the spent fix budget.

A review nudge opens with one checklist of every open blocking blocker (must-fix, critical, description) of the PR's
ledger, across all rounds, never a follow-up, then the latest review comment (OC-47). A review nudge is at most one per review text and PR head of a run (`ReviewRepoll`, `ReviewRepolls`): the same pair
again sends and counts nothing, the task keeps gating on a `gate_poll` timer and pauses after 20 reads without news. The
memory is the loop's, so a restart may send one extra nudge. Before a review nudge the gate checks for a fresh review
of the unchanged head (`freshReviewTurn`): a failed computed fact that passes now, a fresh review still running, or one
that is still not ready, which pauses the task once; see [review](review.md#a-fresh-review-of-an-unchanged-head-scenarios-oc-63-to-oc-67).

A run that used `DiagnosisAfterFixRounds` (2) fix rounds and goes red again with a CI or conflict cause is not nudged
a third time: it is handed over once to a diagnosis run on the project's `model_rules.upgrade` model (AW-39), whose
handover asks for the root cause first. It needs an upgrade model that differs from the task's model, a Claude
worker and a run left under `max_runs_per_task`. The `worker_nudged` event with the detail `diagnosis` marks the
task's one use; later runs take the task's stored model again.

Red-cause breaker (GH-33): a CI red whose red cause equals that of the task's previous red CI verdict is
not nudged. The cause key lists the sorted failed checks, each with its failing step and normalised first error line
read from the failed CI log (`digest.Job.FirstError`); the gate verdict stores it in `cause`, and a check or a
verdict without it keeps the plain check name. The first repeat starts the diagnosis run above with the failure in its handover and records
`breaker_opened` (`diagnosis: <checks>`); a further repeat, or a repeat the diagnosis run cannot start for, records
`breaker_opened` (`paused: <checks>`) and asks the owner, never auto-answered, with `resume` recommended. Another
cause nudges as usual.

Runaway runs (AW-40, AW-41): before a handover or a continuation starts a run, the scheduler compares the lead of the
task's last `RunawayRepeats` (2) runs: the first worker question of a run (`tool`, `transcript` or `dialog`), else its
`blocked` text, folded by case and whitespace. Equal non-empty leads start no run: the task is paused with the detail
`runaway: ...` and the owner gets one stuck question naming the lead with `cancel` and `redirect` (free text, required).
A redirect queues the task with the text as its `task_resumed` reason, which the next handover carries; runs up to the
one the question names no longer count.

### Failure triage

Failure triage (TR-1 to TR-9; idea adopted from herdr-spec-kit's triage skill): a CI or verify red that would end in
a failure handover (the run used `DiagnosisAfterFixRounds` fix rounds, its next fix round spends
`fix_rounds_per_run`, or its red cause repeats as in GH-33) first gets one triage of the run, when `Deps.Triage` is
set. The triage is a headless run (`internal/triage`) on the picker model (`roles.picker.model`, else
`picker.model`) in the project directory, read-only (`Read`, `Glob`, `Grep`), capped at `triage.MaxTurns` (8) turns
and `triage.DefaultTimeout` (5 min), under a `triage` lease. Its prompt carries the task text, the red and the red
cause key (failing step and first error). Its last line must be `TRIAGE <class>: <diagnosis>`; its tokens are fix
usage labelled `triage`. While it runs, a red of the task waits for it; a run is triaged once.

The cause key's first error skips nix progress lines (`copying path`, `building`, download sizes) and, when the first error
line is the `make: ***` or `##[error]` terminator, is the last non-progress line before it (TR-7); only a real fetch
error (`unable to download`, an HTTP error) reads as an environment cause.

The failed log is read per failed job through the jobs logs API, so a finished failed job is readable while sibling
jobs of the run still run; the run-level `--log-failed` is never the only source. A Playwright failure (the `N) [project] › file:line › name`
or `✘` line, then its `Error:` line and expect diff) is the job's first error, before any generic stderr noise such
as a Fontconfig warning, and its spec file counts as a failing test file (TR-8). Before the triage run starts, fanind
reads that digest: an unreadable log is class `failed` with the diagnosis `logs unreadable: <reason>`, never
`environment` (TR-9); a deterministic red of tests or lint inside the task's own `allowed_paths` is class `capability`
with the diagnosis `the task's own test fails: <step>: <first error>`, so the run resumes with the extracted failure
and no triage run is spent. Both decisions are recorded in the PR's `## Decisions (self)`.

| Class | What follows |
|---|---|
| `brief`, `environment` | No new run: `needs_owner` with `blocked <agent>: triage <class>: <diagnosis>; evidence: <cause>; recommended: <fix>, then resume`; the stuck question recommends `resume`. |
| `flaky` | Nothing is rerun, not even to classify or gather data: the task stays red and only a new head can turn its gate green ([gate](gate.md#a-red-head-stays-red-scenarios-gh-83)). fanind queues one high-priority fix lane task `fix(test): red outside the diff: <suspect>` (the digest's first failing test, else the failed checks, else `fanin/verify`; an open task naming it or a lane task fixing it is named instead, CH-39). Its text names the task, run, PR, red head, red cause, the count of red reads of that head and the diagnosis, then the CI log digest, which lists each failed step's `-test.shuffle` seeds. The suspect is recorded for the run with that fix task. The red path then goes on as for `capability`, and the fix nudge of each red on that head ends with `triage flaky: <diagnosis>; fix task <id> queued for <suspect>; the red stands on head <H> until a new head`, so the worker knows the red stands. |
| `capability` | Today's path (diagnosis run, breaker, fix nudge or `fix_budget` rollover). A handover of the run carries `Triage (capability): <diagnosis>` as an open item, and its reason starts with `triage capability: `. The breaker then compares the red with the one before the triaged head, as without the triage. |
| `failed` | A failed or timed-out run, junk, an unknown class or a lease an earlier fanind left: today's path, unchanged. Never a pass. |

A new fix task of a red base branch gets a `fix_origin` event (UI-30): the `head` attr is the red commit, the `pr` attr the
PR number its headline ends with (`BranchHead.Title`, GitHub only), and the detail `fixes red <base> after #<pr>`, or
`fixes red <base> at <short sha>` without a PR number.

The triage request carries the task's decisions the worker recorded with `fanin_decide` (question, chosen option, why),
and the prompt says a choice listed there is never owner-only: such a red is never class `brief` for that choice and
goes to the worker as a fix nudge (TR-10). A description-only red does not pin its head
([gate](gate.md#a-red-head-stays-red-scenarios-gh-83), GH-93).

Each outcome appends a `triaged` event of the run with the class in `triage_class`, the red head in `head` and the
diagnosis as detail; the snapshot's and task read's `task.triage` is the latest class.

A ready PR waits gating for the owner's go. A red re-gate under the merge (see Merge) takes the same nudges; the
go stands, so a ready PR after the fix merges without a new go; a conflict there is CF-3. A re-gate that finds a
head without a review that fanin has not reviewed starts fanin's review as the gate turn does and nudges nobody;
the go stands, so a ready review merges and a not ready one sends its blockers (OC-41). Under `merge.policy:
go` a go stands only for its own head: a ready verdict for another head drops it and waits for a new go.

## PR head trigger (GH-39 to GH-43)

The gate also starts on a new PR head without a worker report. fanind reads the head of a PR task that is
`gating`, or `running` with a known PR (a `done_pr` result of an earlier run, and a latest run that works, stalls or
was reported by a head move). Two triggers read it: a forge `push` webhook for the PR's branch (`sched.HeadSeen`,
see [intake](intake.md#webhooks)) and each reconcile pass (`ReconcileEvery`) as the fallback. A task with a head
read or a gate read in flight is read by the next pass.

- head = `gated_head`: nothing.
- head ≠ `gated_head`, task `running`: as if `done_pr` had come. The run moves to `reported` (detail `PR head
  moved`) with its stall and timeout timers disarmed, then the head check, hygiene and scope run as for `done_pr`
  and the gate starts on that head.
- head ≠ `gated_head`, task `gating`: the old head's gate wait ends and a fresh gate turn starts on the new head,
  unless a gate read, a merge or a hold is in flight; the next pass retries then.
- head unreadable (the gate reader or the PR read fails): `sched: PR head unreadable, no gate started` at error
  level; nothing starts and no verdict is recorded.
- an empty `gated_head` (a task gated before the column existed) takes the head read without a turn.

`gated_head` is set in the transaction of the `gate_started` event, survives a restart with the loop state and is
dropped when the task ends. This trigger is how a fix push after a nudge is gated again: the nudges ask for no
report (GH-60). A `done_pr` that comes after a head-triggered turn starts no second turn: the task is
already `gating` and its gate timers stay armed (GH-41).

## Review run (OC-3, concept D5)

A GitHub head whose checks are all green and that has no `fanin/review` status is RED with cause `no_review` and
the head (`gate.Result.Head`). For a PR or an analysis task the scheduler then starts `Deps.Reviewer` on that head
(fanind:
`review.Reviewer` with the project's `review_skill`, `review_model` and `review_timeout`, see
[`review.md`](review.md)) in the background:

- One run per task at a time; a gate read while it runs starts none. The run takes no worker slot.
- Before the run starts, fanind catches the branch up (OC-21): with `Deps.Hygiene` set it merges `origin/<base>` into a
  behind branch and pushes it, in the background. A merge is a new head, so no review starts for the old one
  (`ReviewCatchUp`); a `gate_retry` due at once reads the PR, waits for CI on the merged head and reviews it. A
  conflict starts no review (`ReviewCatchUpConflict`, re-read after `gate.WatchInterval`); a failed catch-up asks
  the owner like PH-4. A head that is not behind is reviewed at once.
- With `gate.review_parallel` (the default, GitHub only) the review starts with the gate turn instead (GH-44): a
  gate turn that waits for CI on a head without a `fanin/review` status and not yet reviewed starts the run at once,
  and CI is waited for in parallel. GREEN needs both on the same head; a red check nudges `nudge-fix`, review
  blockers while CI runs nudge `nudge-review` (the gate's RED, GH-46), a red check and blockers of one head one
  nudge (GH-17). A nudge back to work, or a new head gated (GH-39), cancels the running review: its lease ends,
  its ctx is cancelled (`ReviewCancelled`), and its late result finds no lease and is dropped (`LeaseStaleLog`,
  GH-45, GH-47). No new review of the task starts until that result is back; then a gating task gets a
  `gate_retry` due at once, which reviews the current head. `false` keeps the serial order below (GH-48).
- The run checks on its own read that the PR still has that head (OC-13). If
  not (`review.ErrNotSettled`) it reviews nothing, counts no attempt and arms a `gate_retry` due after
  `gate.WatchInterval`; the gate reads the head again and reviews the head it finds.
- Every run ends with one log line and one event, both with the PR and the head (OC-14): `review_posted`
  (`sched: fanin review posted`), `review_timed_out` (a `headless.ErrTimeout`: `ReviewTimedOut`) or
  `review_failed` (`ReviewFailed`, or `ReviewWaits` when not settled); the last counted attempt logs
  `ReviewCapped`. The event detail reads `#<n> head <sha>`, with `: <error>` when the run failed.
- Before the run starts, a `gate_retry` due after 60 s is armed, so a run cut short by a restart starts again.
- A posted verdict arms a `gate_retry` due at once: the gate reads the PR again and sees the new status.
- A failed run posts nothing, logs `sched: fanin review failed, the next gate tick runs it again` with the error and
  arms a `gate_retry` due after 60 s; that read starts the review again. The task stays gating, nobody is nudged.
- Failed runs are counted per head (`ReviewAttempts`, 3): no comment, an unreadable verdict, a timeout or any other
  error. The third failure on one head logs `sched: fanin review failed on every attempt, the owner gets the task`,
  arms no retry and stops the project as a broken gate (see Broken gate) with the cause
  `fanin review of head <sha> failed 3 of 3 times; review it by hand or post fanin/review on the head: <error>`.
  A new head, a posted verdict, the hand-over or a cancel starts the count again.
  The count and its head are part of the task's loop state, written with the review's end event, so a restart
  keeps them (SP-18).
- A new push is a new head without a status, so the next read starts a new run. A head fanin already reviewed
  that still reads `no_review` goes on as RED, review: one review per head (OC-15). A red or pending head is
  never `no_review`, so it starts none, and the PR hygiene runs before the first gate read.
- The run gets the head fanin reviewed last on the task (`since`, the loop state's review head, "" for none), so a
  fix push on a not-ready review can be reviewed on its own diff (OC-16, [`review.md`](review.md)).

## Broken gate (GH-20)

A gate that cannot reach a verdict stops its project instead of freeing the slot for the next task. Two causes
count: the review run failed on every attempt on one head (`ReviewAttempts`), and a required check nobody posts
while a run of the head was active (RED `unposted`, see [`gate.md`](gate.md); one that never started with nothing
running is RED `never_started` or `behind`, scoped to its PR, GH-59), for a PR or an analysis task. In one transaction the scheduler:

- sets a `stop` hold on the project with reason `broken gate #<n>: <cause>`, or reuses the project's active
  `stop` hold, so a second broken gate sets no second hold;
- moves the task to `needs_owner` with `ERROR #<n>: <cause>; new workers and merges held for all slots until
  'fanin hold lift <id>'` and asks the stuck question (OA-16), whose text carries that detail; without an owner
  channel the detail goes out as a note.

It logs `sched: the gate cannot reach a verdict, the project is held` with the PR and the hold. The task asks once:
it stays `needs_owner`, so no later tick asks again. The hold stops every fresh worker of the project, including
the ones the PR limits (CH-8) let through, and its merges, like a `stop_all` hook hold (MG-9); other
projects go on. Running workers go on. `fanin hold lift <id>` lifts it: the held merges start again and the next
step fills the free slots; the task itself waits for the owner's answer to its question.

A later gate of the same PR that is green (review included) lifts the hold by itself (GH-92): the scheduler lifts
the project's active `stop` hold whose reason starts `broken gate #<n>:` for that PR's number, with a
`hold_lifted` event ending in `a later gate of the PR is green`, and the merge goes on. A `stop` hold with any
other reason (set by the owner, a hook or another cause), or one of another PR, stays. When a second broken gate
reused the first one's hold, the hold keeps the first PR's number and lifts on that PR's green gate.

## Forge CI outage (GH-56)

A RED `forge_outage` (the head's runs ended in `startup_failure`) is the forge's fault, not the gate's. With
`Deps.Outages` set, the scheduler sets one `merge` hold on the project (reason `forge CI outage #<n>: <cause>`, or
reuses the active one), asks the owner nothing, arms the task's `forge_outage` timer at `gate.github.status_interval`
and logs `forge_outage` `held`. Workers keep starting. Each firing reads the status page off the loop
(`gate.github.status_url`, component `gate.github.status_component`): not operational or unreadable logs `degraded`
and polls again. Operational reruns the head's `startup_failure` runs once (`gh run rerun`), logs `rerun`, lifts the
hold, disarms the timer, logs `lifted` and reads the gate afresh. A `startup_failure` on the head already rerun logs
`persisted` and is a broken gate (GH-20). Without `Deps.Outages` the outage is a broken gate at once. The
reconciliation pass lifts an outage hold that no gating task polls for any more (the task was cancelled).

## Opencode delivery (OC-1, OC-2, OC-6, OC-18, OC-19, CF-4)

An opencode worker commits in the sandbox and reports `committed` with its `oc/<slug>` branch; it opens no PR.
On `committed`:

- from any worker kind but opencode: the report service already refused it (OC-18), so this is the backstop. A
  worker that opens its own PR is first nudged like `pushed` (`nudge-pushed`, OC-22: an interim committed while it
  waits on background work), the run stays open; the next one: the
  owner gets `ERROR <branch>: COMMITTED from a <kind> worker …` (OC-2). A `done_pr` the same live run reports
  afterwards, while the task's last move to the owner was an ERROR, moves the `needs_owner` task back to `running`, closes its stuck question and gates the PR (OC-19);
- without `Deps.OCDeliver`, or without the project's reviewer (`Deps.Reviewer` for `review_kind: claude`,
  `Deps.OCReview` for `review_kind: opencode`): the owner gets an `ERROR`, the branch is left for a hand push;
- else, in the background, `OCDelivery.Deliver`, then under `review_kind: opencode` `OCReviewer.Review`. Either
  error goes to the owner as `ERROR <branch>: <cause>` and the gate never runs (OC-6). On success the run's result
  becomes `done_pr` with the PR, and the PR path above takes it, head check first. Under `review_kind: claude` the
  head then has no `fanin/review`, so the Review run below reviews it once CI is green, with its retries and its
  cap (OC-11); `oc_merge` applies to the verdict after it. A task that moved on meanwhile is left alone. A stop
  during the delivery or review asks no owner; the task stays running with its `committed` result.

fanind wires `OCPush` on the project's forge as `Deps.OCDeliver` and `review.Opencode` as `Deps.OCReview`
(OC-12).

`OCPush` is the real delivery, all git through `runtime.Runner` in the project's checkout:

1. Refuse a branch that does not match `oc/[A-Za-z0-9._-]+` (`ErrOCBranch`) and a project whose forge is not
   GitHub (`ErrOCForge`).
2. `git remote get-url aiagent`; a missing sandbox remote is `ErrOCRemote` with the `git remote add` fix.
3. `git fetch -q aiagent +refs/heads/<b>:refs/remotes/aiagent/<b>`; a failure is `ErrOCFetch`.
4. `git push -q origin refs/remotes/aiagent/<b>:refs/heads/<b>`: fast-forward only. A refused push, a rewritten
   branch included, is `ErrOCPush` (`it is never forced`, CF-4).
5. Reuse the open PR whose head is the branch; else open one with the branch tip's subject as title and
   `OCPRBody`, which names the reviewer of the project's `review_kind` (the Claude review with its skill and
   model, or opencode in the sandbox).

## Merge (MG-1 to MG-6, MG-8, MG-11, MG-20, MG-22, RP-27, LN-6)

The owner's go (`owner_go`) on a gating task whose latest run reported `done_pr` merges it, when `Deps.Merger` is
set. `Deps.Merger` needs `Deps.Hook` and `Deps.StateDir`, else `New` returns `ErrMergeDeps`. One merge per project
runs at a time ([ADR-0015](../adr/0015-serial-merge-under-a-project-lock.md)):

- The merge takes the project lock (`store.AcquireLock`, holder the task ID, lease `merge.lock_lease`) and renews it
  every half lease. A held lock is waited for up to `merge.lock_wait`; a longer wait goes to the owner as
  `ERROR #<n>: merge lock of project <p> held for over <wait> by <holder>`. An expired lease of a dead holder is
  taken over (MG-3). A lock lost to an expired lease is only logged, on renew and on release: the merge goes on.
- Under the lock it checks the holds (`store.MergeHold`). A held merge logs `merge_held` with `paused #<n>: merge
  held (<kind> hold <id>: <reason>) (worker <agent> still open)` and waits; a `hold_lifted` of the project starts
  every held merge again. The holds are checked only under the lock, so a merge that waits for the lock is not
  paused by the hold of the hook running before it.
- Under `merge.policy: go` a go bound to a head always re-gates under the lock; a green head other than the go's
  gets a new ready verdict and waits for a new go (MG-12).
- After a wait for the lock, and on every retry of a held merge, the gate is read again (`gate.Watcher`): another
  merge may have changed the base. A red re-gate sends the run back to working with `re-gate #<n> <verdict>`
  and the `nudge-regate` nudge; the go stands, so the next green report merges without a new go. A pending
  re-gate reads the gate again on its timers and merges once it settles green. An unreadable re-gate, or none
  without `Deps.Gates`, goes to the owner.
- A gate timer that falls due while the task's own merge is in flight is disarmed and reads nothing (MG-11); the
  merge's end decides the task, so a MERGED read of its own PR never takes the closed-PR RED path. A merge step
  that fails logs `task_id` and `run_id`. A MERGED read of a PR whose merge fanind did not make asks the owner.
- `Deps.Merger.Merge` squash-merges the PR bound to a head (MG-6, MG-20), never to an empty one: the go's head,
  else the head of a green re-gate, else the ready head. Every green verdict records its head as the ready head
  (`task_loop.ready_head`), so a merge on its own, after a go or after a restart is bound to the head the gate
  passed. A go promotes the ready head to the go's head only for a PR task; an analysis task's go merges the
  ready head without a re-gate (MG-1). With no head known (no ready head, e.g. loop state of an older version)
  the merge logs it and re-gates under the lock instead; only a head that re-gate reads green merges. A NOCI
  verdict (GT-8) has no head: its go re-gates, and a Gitea re-gate that finds no checks reads the PR once more and
  binds the merge to that head while it still has no checks (a different go head is a moved head).
  `merged` is logged and the task moves to `post_merge` with `merged #<n>`. A head that moved (`forge.ErrHeadMoved`, before the merge or refused by the forge) merges
  nothing: the go head is dropped and the task gets a new gate turn, as for a moved re-gate. The refusals are counted per task; a move that is only fanind's own base sync (its branch update, or a new head that differs by merge commits only) gates again and is not counted (MG-37); a stale head is always synced, never skipped for a forge that would merge it as is; the `merge.moved_rounds`-th (default 3) in a row asks the owner instead (MG-36), and a merge, a conflict or an owner question resets the count. A PR the forge
  refuses as not mergeable (`forge.ErrNotMergeable`, no auth hint) ends its run and queues the task for a fresh run
  with a `task_resumed` event `merge conflict, new run: ...` that merges the base into the branch, runs the CI
  mirror and pushes; the gate then starts on the new head. After `merge.conflict_runs` (default 2) such runs the
  owner is asked and the stuck question recommends `resume`, not `retry gate` (MG-23). Any other failed merge goes
  to the owner.
- A store error in the merge is retried after the backoff of an expired lease (1, 2 and 4 min, at most
  `merge.retry_attempts`), each retry a `merge_retried` event with `reason=store_error` (RP-27). Before the forge
  call the whole merge runs again; after a forge merge only the record is retried and `Merge` is never called
  again. Once the attempts are spent the error stands as a failed step. A store error after the record (the CI
  hold or the hook) is not retried.
- The squash commit reads like a hand-written Conventional Commit (MG-6): the subject is the PR title plus
  ` (#<n>)`, the body is a summary of the PR description followed by one trailer paragraph: the `merge.trailers` lines, then the trailers of the PR commits and of the
  PR description's trailing trailer block, deduplicated. The summary
  (`forge.SquashSummary`) drops HTML comments, fenced blocks, headings, checklist items, attribution lines and the
  sections `Test plan`, `Testing`, `Tests`, `How to test`, `Setup`, `Checklist`, `Verification` and `Screenshots`,
  and keeps at most 12 lines. An empty description gives a body of trailers only. A title without a Conventional
  Commit type (`feat`, `fix`, `docs`, `chore`, `refactor`, `test`, `ci`) or a malformed trailer merges nothing
  and goes to the owner as a failed merge.
- The post-merge hook (`internal/hook`) runs in `Deps.StateDir` under a merge hold. On success the run ends
  succeeded, the task `done` and the pane is closed. A failed hook leaves its hold: the PR counts as merged, the
  detail is `ERROR #<n>: post-merge hook failed: <last line>; merging held for all slots until 'fanin hold lift
  <id>'` and the owner gets a note. A restart inside the hook keeps the hold (MG-5) and runs the hook once more
  with attempt 2, or ends the task as failed (see Restart, RP-26).
- The hook runs `sh -c <post_merge_hook>` through `runtime.Runner` with `FANIN_PROJECT`, `FANIN_PR`,
  `FANIN_MERGE_SHA` (the merged head, stored as attr `head` on the `merged` event), `FANIN_TASK_ID`, `FANIN_HOOK_RUN_ID`
  (`<task id>-<merge sha short>`) and `FANIN_HOOK_ATTEMPT` (1 or 2), and no lane variable (MG-21). A hook must be
  safe to run twice for one run id; `hook.retry: false` opts a project out of the retry. An empty
  `post_merge_hook` runs nothing and holds nothing.
- `post_merge_fail` picks the hold kind (MG-9). `hold_merges` writes a `merge` hold. `stop_all` writes a `stop`
  hold, which also stops every fresh worker of the project: `nextTask` skips the held tasks, and a task held while
  its picker ran is logged with `paused: stop hold, no new worker` and the hold's id and reason. Running workers go on. Its failed
  detail reads `merging and new workers held for all slots until 'fanin hold lift <id>'`. The lift starts the held
  merges again and the next step fills the free slots.
- `post_merge_hook_timeout` kills the hook through its ctx on `Deps.Clock` (MG-10). A killed hook fails like a
  non-zero exit, with the last line `post-merge hook timed out after <d>`.

### Pre-go check (GT-8)

With `pre_go_check` set, a PR that waits for the owner's go runs `Deps.PreGo` (`internal/hook`, `hook.PreGo`)
before the `ready` verdict: fetch base and branch, a throwaway worktree under `<state dir>/prego/`, `sh -c` the
command there with `FANIN_PROJECT`, `FANIN_PR`, `FANIN_BASE`, `FANIN_BRANCH` and `FANIN_BASE_REF`, then the worktree
is removed. The check runs off the loop under a `pre_go` lease (see Activity leases); the lease marks the task and
a go that arrives meanwhile is kept as the standing go and merges after the verdict. Its stdout (lines joined with `; `, at most 600 runes) ends the ready
detail. A failed check, a fetch or worktree error, a missing `Deps.PreGo` or an empty run branch goes to the owner as
`pre-go check #<n>: ...` and never merges (FP-6). With `pre_go_check_host` the check runs over ssh instead (GT-13, see [gate](gate.md#pre-go-check-on-another-host-scenarios-gt-13)). User interface: `docs/user/pre-go-check.md`.

### CI hold (MG-8)

`Deps.BaseCI` reads the checks on the head of the project's base branch, with the head's SHA. Every check on the
base head counts as required. Per check name only the newest completed run counts (by its end time); pending runs
are not completed. The base is:

- red when the newest completed run of a check failed; a cancelled or skipped run never makes it red, so a run
  superseded by a newer one counts by the newer one;
- green when it is not red, no check is pending, the newest run of every check succeeded or was skipped, and at
  least one succeeded;
- unsettled otherwise (a pending check, a cancelled run with nothing newer, no checks).

Before a merge the base is read. With no `ci` hold, a red base creates an owner task `fix red CI on <base>:
<names>`, a `ci` hold naming it as the fix task, in one transaction; the hold's `hold_set` event arms its `ci_hold` timer,
and the merge is then held. A `ci` hold stops every merge but its fix task's, and every fresh worker but the fix task's: `nextTask` skips
the held tasks, and a task held while its picker ran is logged with `paused: CI held, no new worker` and stays
queued. The fix task never waits for a slot: with every slot used it takes slot `max_parallel + 1` (see Slots).
The fix task's own merge skips the base check and lifts the hold with the merge; the project's other live workers
get the `nudge-ci-fixed` nudge, and a nudge that fails is named in the merged detail.

The hold is re-read against the base as it is now: before each merge it holds, and every `CIHoldRecheck` (5 min)
on its `ci_hold` timer, which `Run` arms at its start for a hold that has none. A green base lifts the hold with
the detail `ci hold <id> lifted: <base> green at <sha>`. In the same transaction a fix task that never started (queued,
no run) is cancelled with `ci hold <id> lifted: <base> green at <sha>, fix not needed`. Then every live worker of the
project but the fix task gets the `nudge-ci-fixed` nudge; a failed nudge is logged. A red or unsettled
base keeps the hold; the timer reads it again, and disarms once the hold is gone.

A green lift tells the fix task that its red is gone (MG-35, `ci_green.go`). A live fix run gets `nudge-ci-green`
(event kind `ci_fixed`); a fix task in `needs_owner` whose last run reported `nothing` ends `done` with
`CIRedGoneDetail` (`ci fix not needed, the red base is green again: <text>`) and its questions close. An unfinished
fix task with an open PR adds `; fix task <id> keeps PR #<n> open` to the lift cause, so the `hold_lifted` event names
the PR; the done detail names it too. A green read counts only for a head newer than the hold's red head
(`olderGreen`): a head that is not `BaseSHA` and whose checks all ended before the hold opened is an older head, a
stale read, and keeps the hold with `CIOlderGreenLog`. fanind cannot order commits from a forge head read, so the
check times stand in for the order; a check without a time proves nothing and counts as newer, and a green re-run on
the red head itself lifts the hold.

The owner cancelling the fix task reads the base at once: green lifts the hold as above; red, unsettled or
unreadable keeps it and asks a `stuck` question about the cancelled fix task (`keep ci hold` leaves it to the timer, `lift ci
hold` lifts it now, see [owner](owner.md)).

A fix task that reports `nothing` while its hold stands first reads the base off the loop (MG-35): a green newer head
lifts the hold and ends the task `done` with `CIRedGoneDetail`, without `needs_owner`. A red, unsettled, older or
unreadable base (the error is named in the detail) makes it `needs_owner`, and the owner is asked once to lift the
hold, requeue the fix with a hint or keep the hold (MG-17). A lifted hold never reopens for the same red head SHA.

A red that only the next merge can heal clears without the owner (MG-18). The fix task's prompt (`CIFixGuide`) asks it
to land a commit of its own, e.g. a dated docs note, when no code fixes the red; its PR merges under the hold as the
fix. It ends with the timing rule (`prompt.TimingRule`, QL-40), as do the suspect-test and flaky-triage fix tasks. Once the fix task reported `nothing` and the base is still on the head the hold opened for (`BaseSHA`), any PR
green on every gate merges under the hold (`healsRed`); the timer or the next merge lifts the hold on a green base.
A base on another red head, or a fix task that reported nothing else, keeps the merges held.

A green PR that is a draft (`forge.PR.Draft`, `gate.Result.Draft`) is never merged: the task waits in `gating` as ready
for go with one `gated` question and the note `DraftNote`, and a re-gate under the merge lock that still reads a draft
waits again instead of calling the forge (MG-19).

### The gated question and its Go (MG-15, MG-16, MG-34)

A green PR that waits for the owner's go raises one `gated` question (`askGated`). The question stores the PR head it
was asked for (`model.OwnerQuestion.Head`, column `owner_questions.head`), the head of the green verdict. Its options
are `Go` (`model.GatedGo`) and `Leave it`; `Leave it` only acknowledges it.

`Go` is the owner's go for that head: `owner.Service` records the answer and appends `owner_go` with the attr `head`
in one transaction (`answerGatedGo`). Before it does, it reads the task's known heads (`Tx.PRHeads`: `gated_head`, the
head of the last gate turn, and the head of the newest gate verdict); when either is set and is not the question's
head, the answer is refused with `owner.ErrHeadMoved` (which also wraps `ErrNotReady`, 409), nothing is recorded and
the question stays open. The scheduler binds a go that names a head to that head (`goHead`) instead of the ready
head, and drops it, starting no merge, when the task's gated head is already another one; the re-gate under the merge
lock then merges only that head (`mergeEnd.moved` for any other). `goWhileDown` reads the head of the stored
`owner_go` too. `fanin go` names no head and keeps binding to the ready head (MG-12).

The stuck check (`watchGated`, MG-16) raises a gating task whose newest verdict is green but not ready and that waits
on nothing after `loop_stall_after`. That verdict may be for a head that moved before fanind's head poll saw it, so the
check never asks from the stored verdict alone: it reads the gate of the PR once off the loop (`recheckGreen`, one
`gate.Read` per task at a time, `stuckReads`, which counts as something the task waits on). Back on the loop
(`stuckRead`) it asks only when the task is still gating on the same verdict, still waits on nothing and the read is
green on the verdict's head (any head when the verdict names none); the question carries that head. Any other read, a
moved head, checks not green, or an unreadable gate, asks nothing and starts a gate turn on the current head, so the
task keeps gating and the gate of the new head decides. Without `Deps.Gates` it asks from the verdict.

A base that went red without a fanind merge gets its hold from the base watch (MG-24 to MG-26). `Run` arms one
`base_watch` timer per project with `Deps.BaseCI` (no task, due every `BaseWatchEvery`, 5 min; a project added by a
reload gets one too). Each tick re-arms, then reads off the loop, one read per project at a time, under the
project's merge lock (holder `base-watch`; a held lock skips the tick, as that merge reads the base itself). With an
active ci hold it reads nothing. Otherwise it reads the base head with `BaseCI.BaseChecks` and judges it with
`baseVerdict`: a red head that is not red on `merge.head_only_checks` alone goes to `openCIHold`, the same call the
merge path makes, so a head whose hold was lifted (`LastCIBase`) opens none and the fix task is the one `openCIHold`
adopts or creates under fanin-609's one fix task per cause; the watch queues no task of its own. Green or unsettled
does nothing. An unreadable base, or a fix PR `adoptableFix` cannot read, is logged (`BaseWatchUnreadLog`) and noted
to the owner once per project until a read succeeds; it is never a hold. The owner can still open one with `fanin
hold add ci` (see [owner](owner.md)).

A ci hold has a `scope` (SCENARIOS FX-2): `base` (default) is lifted by a green base head or its fix merge; `branches`
only by its fix merge. `recheck` reads no base for a branches hold, `liftGreen` refuses it, and `liftBecause` cancels no
queued fix task of it. `holds.scope` and `holds.prs` (comma-separated PR numbers a branches hold covers) come from
migration 0083; the snapshot shows both.

The shared-red detector (SCENARIOS FX-3, `shared_red.go`) opens a branches hold on its own. In `redPR`, before
`parkOnHold`, a pure CI red (no further cause) of a PR is reduced to the digest cause key of its failed log (checks,
kind and failing tests; a red without a test or with an unreadable log counts toward none, the latter appends
`shared_red_unreadable`). The loop keeps the last key per PR task (`sharedReds`, in memory; a green verdict, another
cause or the task's end drops it). When `projects.<p>.shared_red_min_prs` open PR tasks hold the same key and no ci
hold stands, one transaction opens a ci hold with scope `branches`, reason `model.SharedRedPrefix` plus the checks
and the PR list, on one fix task: the open lane task `LaneMatch` finds for the cause, else a new owner task (fix lane,
priority high, prompt with the PRs and the digest). Each PR's tests are linked to the fix task in `suspect_tests`, so
`parkOnHold` (which reads the checks after either reason prefix) parks a PR red only on them and nudges one red on
another test. A standing shared-red hold folds a further cause in: its checks, PRs and fix cause grow, the fix task's
prompt names it while the task has not started, and `shared_red_opened` is appended again; a base hold is never
touched. A PR gated red before the hold opened took its fix round and parks on its next red. The lift is the
branches hold's (fix merge only); `LiftHoldBecause` appends `shared_red_lifted` for a hold with the shared-red reason,
whoever lifts it. The in-memory keys start empty after a restart, so a restart delays a detection and never causes one.

Boundaries of the base watch:

- fanin-610: everything after the hold is open (fix task, parked PRs, lift, nudges) stays fanin-610's; the base
  watch only decides when to open it.
- fanin-612: its part of the hold path stays as fanin-612 leaves it; the base watch does not touch it.
- fanin-397: the base watch adds no merge-step behaviour and no new lift rule; the existing lift path lifts its hold
  and nudges the live workers to merge `origin/<base>`.

A new hold adopts an existing fix: `adoptableFix` takes an unfinished task titled `fix red CI on …`, else the first
unfinished task whose PR (`Task.PR`, or the PR of its last `done_pr`) `Deps.CIFixes.FixesRed` calls green with a
diff that touches a failing job; without `Deps.CIFixes` only the title rule applies, and an unreadable PR goes to the
owner like an unreadable base, with no hold. The hold stores the base head SHA it opened for (`Hold.BaseSHA`);
`openCIHold` opens none while the newest ci hold of the project, lifted or not, has the head's SHA. The timer also
asks `CIFixes.Merged` for the fix task's PR: a merged PR lifts the hold (`fix PR merged #<n>`) through the same
`liftBecause`, which cancels every unstarted `fix red CI on …` task of the project and nudges the live workers.

A fix task that reports `nothing` while its hold stands goes to `needs_owner` with `ci fix found no code defect, hold
stays: <text>`; the hold stays, so the red head is not held again. A base red only on checks named in
`merge.head_only_checks` (they judge the head commit, so only the next merge turns them green) opens no hold, and a
merge goes through a standing ci hold then (`Store.MergeHoldThrough`); a `merge` or `stop` hold still holds it.
The merge of a task with `fix_lane` set also passes a ci hold of its project, its fix task or any other lane task
(`admitFixLane`, MG-19): `mergeHeld` appends `merge_admitted` (`merge admitted past ci hold <id>: fix lane`) and asks
`MergeHoldThrough` again, so a `merge` or `stop` hold still holds it. The ci hold stays until its own recheck lifts it.

A PR the gate reads as not open (`closed`) is read once through `CIFixes.Merged`: merged outside fanind, the task
ends `done` with `merged outside fanind: #<n>` (a `merged` event, the ci hold it fixed lifted, no post-merge hook);
unmerged or unreadable, it goes to the owner as before. A failed PR hygiene reads the PR the same way (PH-8) and, when
it is merged, ends the task through the merge path: the same `merged outside fanind: #<n>` record, with the PR head
as `head`, and the post-merge hook runs once.

An unreadable base CI is never a verdict. Before a merge it goes to the owner as `ERROR #<n>: CI of <base>
unreadable: <cause>`; on the timer it is logged and the owner gets one note per hold until a read succeeds again.
Without `Deps.BaseCI` nothing is read, the timer only re-arms and no hold is lifted but by its fix or by hand.

### Release hold (MG-31)

A `release` hold (`model.HoldRelease`) carries the release PR in `holds.pr` (migration 0074). `model.Hold.StopsMerge`
is the one merge rule of every hold kind: a ci hold spares its fix task (and `mergeHeld` admits any fix-lane task past it, MG-19), a release hold the task whose PR is its PR;
`Store.MergeHold` takes the task's PR for it, and the snapshot's PR classes and `why` use the same rule. A release
hold never stops a fresh worker (`DispatchHold` ignores it), so nothing is parked and no run starts again.

It opens by hand through `Owner.AddReleaseHold` (`POST /api/v1/projects/{p}/holds/release`, `fanin hold add
release`), one per PR, or in `ownerGo` (`freezeOnGo`) when `merge.release_freeze` is `auto` and the go is for a
release PR (`IsReleaseBranch` or the milestone release role). Its hold_set arms one project timer
`TimerReleaseHold`; every `ReleaseHoldRecheck` it reads each release PR through `Deps.PRs` off the loop and lifts a
hold whose PR is `MERGED` or `CLOSED`. A failed read is logged (`ReleaseUnreadLog`) and keeps the hold; the timer
disarms once no release hold stands. A fanind merge lifts the hold of its PR at once (`laneMerged`,
`releaseMerged`). Every lift goes through hold_lifted, so `retryHeld` restarts the held merges with a re-gate.

## Clashes (CH-30 to CH-37, CH-45, CH-46, CH-48 to CH-53, CH-70 to CH-76)

Parallel tasks of one project must not add the same path or the same number of a numbered series (`clash_series`,
default `adr/(\d{4})-` and `migrations/(\d{4})_`; see [config](config.md)). `internal/clash` is the pure check; `ClashChecks` (`Deps.Clashes`,
nil turns the check off) reads what each open PR adds (`forge.AddedFiles`, so a file a PR only modifies never
counts), the files of `origin/<base>`, and posts `fanin/clash`.

- On every final gate step of a task without a gate error, a background scan lists the PRs of the project's open
  tasks (`openPRs`), reads what each adds and runs `clash.Detect`. The PR with the higher number was opened later
  and yields; the earlier keeps the slot, whichever gated first. An unreadable listing is logged; the merge-time
  backstop still stops the clash.
- For each clash that involves the gated PR, the loop appends one `clash_detected` event to the yielding task per
  pair of PRs and slot (detail `<keep PR>/<yield PR>/<slot>`; never an owner attention item) and tells its worker.
  The note names the other task and PR, the path or number and, for a number, the next free number: one above every
  number of the series on the base and in every open PR's added files at that moment.
- A run that is working or stalled gets the note as a `nudge-clash` nudge. A run that has reported is handed over
  (rollover reason `clash`): the fresh run's prompt carries the note and its report is gated as usual.
- Backstop: under the merge lock, after the re-gate and before the merge, the clash check runs again for the PR.
  When it is the yielding side, `fanin/clash` is posted as failure (`clash with #<n>: <slot>`), nothing merges, the
  worker is told as above (also when the event exists) and the standing go merges the next green head. Otherwise the
  status is posted as success.

### A red fanin/clash (CH-70)

A gate red with cause `clash` (the head's `fanin/clash` failed) is no CI red: `redPR` reads no failed CI log, counts
no fix round and runs neither triage, breaker nor diagnosis run. `clashRed` sends the worker back with `nudge-clash`;
its note is the status description (`clash with #<n>: <slot>`, the other PR and the path or number) and the rule
that the later PR yields and renumbers onto the next free number after the other PR's. The worker's next push is gated as usual: a renumbered head carries no `fanin/clash` failure and goes
green. A task that got `ClashNudges` (3) clash nudges, counted over its runs as in CH-46, and is still red for a
clash goes to the owner (`ClashUnresolved`) instead of another nudge. A clash beside failed CI checks is named in
the fix nudge's reasons; the CI fix comes first.

### Gapless series (CH-45)

A series in `clash_gapless` (default `migrations/(\d{4})_`) is numbered in PR-open order, so the later PR of a clash
does not take "the next free number": an earlier open PR still holds the number before it, and the store refuses a
gap. `clashNote.wait` lists the earlier open PRs that add to the series (`clash.Blockers`). `clashTell` then appends
the `clash_detected` event and one `merge_held` event (`ClashWaitDetail`) and sends no note, so the task parks with a
reason and without an owner question; `clashBackstop` still posts `fanin/clash` failure. On `merged`,
`task_cancelled` and a task that failed, `clashResumeScan` reads the waiting tasks (`clashWaiting`: the last
`merge_held` of the task is a clash wait with no `clash_detected` `ClashResumedDetail` after it). A task with no earlier
open PR left in its series gets that event and, when its number is not main's next free one, the note
`merge main and renumber to <n>` through the CH-35 and CH-36 delivery.

### Resumed clash (CH-46)

`recordClash` stores the note in the `clash_detected` event (`note` attr); `continuation` lists the latest one as an
open item of the resumed run's handover. `clashHold` sits in front of the gate for `done_pr` (PR and analysis shapes)
and `pushed`: for a task with a recorded clash it reads `clashRead` in the background and, while the PR still yields,
sets the run working and sends `nudge-clash` (`ClashNudges` at most, then `clashNudgeText` hands over). Otherwise
`release` runs the original path.

### Reserved numbers (CH-48 to CH-53)

A project with `reserve_numbers: true` prevents a series clash instead of repairing it. `internal/reserve` hands
out the numbers of the project's series (`clash_series`, or the defaults) to tasks; the clash detection above stays
the fallback for projects without it and for a PR of no open task.

- The worker prompt lists the series (`prompt.Vars.Series`, `SeriesHeading`) and tells the worker to take every
  number of them from `fanin_reserve`, once per file, never from its checkout.
- `fanin_reserve` (`POST /api/v1/runs/{id}/reserve`) checks the run token, picks the series by its pattern or a
  path of one of its files, fetches `origin/<base>` into the project checkout and lists it (an unreadable base is an
  error, never a number), and records with `Tx.ReserveNumber` the lowest number above the base's highest that no
  task holds: max(base, reserved) + 1, or a number a canceled task gave back. The write transaction serialises two
  tasks that reserve at once; the primary key refuses a second holder.
- A task that moves to `done` or `canceled` releases its numbers in the same transaction (`setTaskState`); a merged
  number is on the base by then. A `failed` task keeps them, it may be queued again.
- The gate (`gate.Target.Reserved`, filled by `forges.For` from `store.PRReservations`) reads the files the PR adds
  and is RED `reserve` for each file of a series whose number the PR's task did not reserve: "call fanin_reserve
  ... and rename the file". The scheduler sends the fix nudge, as for `series`.

### Reserved number wait (CH-71 to CH-76)

Numbers of a gapless series (`clash_gapless`) are reserved in order, so a task above lower numbers that other open
tasks hold cannot pass its verify or CI until those merge: the store refuses the gap. That is a wait, as CH-45 is
for a clash, never a failure and never a question.

- `lowerHolders` reads, for each gapless series in which the task holds a number, the numbers other tasks hold below
  its lowest one (`store.SeriesReservations`). A task's lowest number counts, so two tasks never wait on each other.
- `parkOnReserve` runs first on a `blocked` result with reason `verify_red_outside_diff` or `needs_decision`, and in
  `redPR` on a red cause `ci` or `verify` before the shared-red, hold and fix paths. With lower holders it queues the
  task again through `parkAfter` (as BR-8 does): an `after` wait on each holder task, the run ended, one
  `task_resumed` with `ReserveWaitDetail` naming the numbers and tasks, a gating task passing through running. The
  `after` waits keep the series order: 0107 waits on the holders of 0105 and 0106, 0106 only on 0105. Its next run
  is a continuation whose handover reason is that detail, so the worker merges `origin/<base>` first. A `failed`
  holder keeps its number and the queued task waits on it, which asks the owner as for any failed predecessor.
- The wait is read from the reservations, not from the worker's words: no blocked reason of its own, so the MCP
  contract stays as it is and a worker that only says `verify_red_outside_diff` parks all the same.
- A `needs_secret` or `env_broken` block is never parked: it needs the owner or the machine whatever the series.
- A parked waiter takes no `max_active_prs` place: `openPRsOf` gives a queued task with `after` waits and lower
  holders the class `parked` with unpark `reserve_merged` (`reserveParked`), so the holders it waits on still start
  (CH-76).
- `gapHeld` runs at the start of each `fill` of a project with `reserve_numbers`: it reads the holders of its gapless
  series and, when a holder of the last read is gone (a task ended `done` or `canceled` and gave its number back) or
  no read ran yet since the start, starts `gapScan` and starts no task of the project while it is in flight
  (`gapState`); `fill` stops picking while one is in flight. Each continuation asks `gapHeld` again after the pick, so
  the holders are read after the ready tasks: a waiter whose wait the cancel's transaction dropped never starts
  before its renumber, even when the cancel commits between `fill`'s check and its pick. In the background the scan reads the base (`ClashChecks.BaseFiles`, after a fetch)
  and the holders, and `reserveMoves` gives the holders above the base's highest number the next numbers in order; a
  number on the base or below stays, so a merge moves nothing. `gapClose` applies the moves in one transaction only
  while the holders are still the ones read (`errGapStale` otherwise; the next step scans again), with one
  `clash_detected` per moved holder (`ReserveRenumberDetail`, the note in its `note` attr). A live run is told through
  `clashNudgeText`; a queued task reads the note as an open item of its continuation (CH-46). An unreadable base is
  logged, moves nothing and is not retried until the next given-back number.
- The worker prompt adds `SeriesWaitInstruction` to the reserve block: commit, push, report `blocked` with reason
  `verify_red_outside_diff`, never ask.

## Learn trigger (LR-1 to LR-6)

After a red `gate_verdict` is recorded, the scheduler evaluates the learn trigger of the project and the verdict's red
cause and may queue one learn task, or queue a backlog one whose `learn.allowed_paths` are now set; the merge of a
learn PR records its head and time on the learn row in the `merged` transaction. A store error there is logged and
queues nothing. Spec: [learn](learn.md).

## Resume and release (OA-11, OA-12)

The owner's `ResumeTask` queues a `paused`, `needs_owner` or `failed` task again and logs `task_resumed`; its `RunID` names
the run the resume ended, if any (see [owner](owner.md)). On that event the loop drops what it keeps for the task,
as on a cancel, closes that run's pane and frees a merge lock the task still holds.

A queued task with earlier runs is a continuation. `begin` skips the picker and spawns it at once with the last
run's hint, so it keeps that run's worktree and branch, and its prompt ends with the last run's handover (reason
`resumed`, see [handover](handover.md)). The resumed task has one more run: `max_runs_per_task` still counts all
of its runs, so the next spent budget pauses it again.

`ReleaseTask` drops a queued task's `after` waits on `failed` or `canceled` tasks; `Store.Ready` then lets it
through once its other waits are done.

## Stuck tasks (OA-13, OA-14, OA-16 to OA-18)

No task stops silently. A task is stuck when it is `paused`, `failed` or `needs_owner`, or `queued` with an `after`
wait on a `failed` task. A wait on a `canceled` task without a successor is never asked: `AskStuck` first drops it
in the same transaction (`releaseCanceledTx`: `task_released`, one open worker-style decision `release`, why
`predecessor canceled without replacement`, its `stuck` question closed), which covers the cancel itself, the
event-driven check and the start-up sweep (SCENARIOS OA-22). Every path into `paused` or `failed` ends the task's run, so the slot is
free; a `needs_owner` task keeps its worker's pane open. Every scheduler move to `needs_owner` (`toOwner`) asks
`Questions.AskStuckWith` with the move as its `before`, so the state and the `stuck` question land in one
transaction (OA-16); `askOwner` then sends no note of its own, the question's note carries the detail. The loop asks
`Questions.AskStuck` for a stuck task on each `task_state` or `task_created` event that leaves it stuck, for the queued tasks that
wait on a task that becomes `failed` or `canceled`, and once for every stuck task at its start. `AskStuck` stores
one `stuck` question per task (see [owner](owner.md)) and pushes a note; a task with an open question is skipped.
Without `Deps.Owner` nothing is asked. A failed ask is logged and tried again on the next start. A queued task's
`stuck` question does not outlive its wait: the dispatch that starts the task closes it in the same transaction
(`Tx.CloseTaskQuestions`, answer `task started`), so the owner sees no stale question (SCENARIOS OA-14).
On each `task_state` event the loop also asks `Questions.CloseStale` for the task and for the queued tasks that
wait on it: an open `stuck` question whose task is no longer stuck (it ended `done`, went back to `running`, or its
failed wait was resumed) closes with `no longer stuck: <task> is <state>`; a `done` or `canceled` task closes
every open question. On start the loop runs `CloseStale` once for every task of its projects with an open question
(OA-18).

Each step also (decision: [ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md)) calls `Questions.AutoAnswer` for the open `stuck` questions of projects with `auto_answer` on whose
`auto_answer_grace` has passed since they were asked (OA-23); the loop wakes at the earliest such time. An
`owner.ErrAutoRefused` leaves the question to the owner and the loop does not offer it again until it restarts
(OA-25); a question that is not `Retryable` is refused before its grace period ends and logs `auto_refused` once.
Every `askOwner` site sets the flag: `askOwnerErr` derives it from `forge.Transient(err)`, every other site asks a
non-retryable question, and the `task_state` into the wait carries the `retryable` attr that the stuck question
copies. A repeated red (GH-32, GH-33) asks through `askRepeatedRed`: the detail adds the failing tests and first
assertion lines of the failed log and names a failed diagnosis run, capped at `model.FieldCap` characters with the
assertion lines cut first, and a test failure inside the task's
`allowed_paths` sets the `resume` attr, so the question recommends `resume` (GH-53). Any other failure fails the step. `auto_answer: false` offers nothing (OA-26). A question whose task
holds a suspect wait (a hold or fix park) is neither answered nor timed: the lift moves the task on (OA-50).

A `gate_retried` event (the owner's `retry gate`, OA-17) gates the reported run's PR again, as its
`result_reported` would. A `task_marked_done` event (`mark done`) drops the loop's state of the task and closes the
pane of the run it ended, as `task_resumed` does.

## Scope question answers (SC-6, SC-17, SC-19)

A run may wait on several questions at once (fanind's scope question, a worker tool question, a permission prompt)
and the owner answers them in any order. The scheduler acts on the scope answer once the task is `running` again
and the run is still `reported`: on the run's newest answered scope question whose `question_answered` event is newer
than the run's last `result_reported`, whatever question was answered last. `Widen allowed_paths` on a `blocked`
run sends it back to work with a `run_state` event: a `done_pr` the worker reported while the run still waited
(a `late_result` with its `pr` attr) becomes the run's result and is gated, else the worker gets
`nudge-scope-widened`. Its next `fanin_report` is an ordinary `result_reported`. `Leave as is` never sends the run
back: a `blocked` run goes to the stuck question, a `done_pr` is gated with `fanin/scope` red (SC-6).

## Reconciliation (WD-8)

The decision: [ADR-0016](../adr/0016-activity-leases-and-the-reconcile-pass.md).

The reactor is edge-triggered: a lost event or a cut-off turn can leave an open task with nothing that moves it.
A level-triggered pass guards against that: it runs at the first step and every `ReconcileEvery` (60 s, on the
injected clock). It is plain Go over store rows: no LLM call, no worker nudge. It reads the open tasks, their
runs, the armed timers and the open questions. It skips the step while store events are unread, so it never acts
on a view the reactor has not applied yet; after `ReconcileMaxDefer` (3 × `ReconcileEvery`) of skips it reads the rows again, after
the events the step already handled, and runs, so a busy daemon is still reconciled (logged as `sched: reconcile ran
after deferral`, counted by `fanin_reconcile_deferrals_total`). Every repair records `reconciled` with the reason as its detail, in one
transaction with the repair where the repair is a store write:

- A latest run that is working, stalled or reported, has a stored pane, and is not observed: observed again
  (`live run not observed: observed again`). A starting run is driven by its start.
- A running task whose working or stalled run lacks its `stall` or `worker_timeout` timer: the missing ones are
  armed one limit from now (`working run without its stall or timeout timer: armed again`).
- A gating task with a gate wait in progress, no gate turn, held merge or live activity lease (a pre-go check,
  merge or review), and no gate timer: the gate is read in the same pass (`gate wait without a gate read: gate
  read again`). The PR is the one the newest `done_pr` result of the task's runs names, so a later run without a
  result neither strands the task nor leaves a fired gate timer without a read. A task with no such result is
  never left silent, when its gate timer fires or after a restart (SP-21): a latest `blocked` result asks the
  owner with the worker's text, any other kind blocks the task, no result reads the gate of the task's own PR,
  and a task without a PR asks the owner; the gate state is dropped on each exit but the read. A ready verdict that waits for the owner's go has no gate wait and is left alone.
- A running task whose latest run has ended, or whose run's pane is gone and its stream closed, with no picker in
  flight (`running task without a live run: handed over`): a live run with a gone pane hands over to a fresh run
  with rollover reason `lost`; an ended run requeues the task with `task_resumed`, so the dispatcher continues it
  with a handover (as HC-11). A spent `max_runs_per_task` moves the task to `needs_owner` with the blocked detail.
- A `post_merge` task with no live activity lease and no PR read of the pass in flight: its PR is read off the
  loop. Merged, the post-merge path ends as after a restart: the hook runs if it never started, then the cleanup
  (`post_merge task without its merge: PR read again`). Not merged, the task moves back to `gating` in the same
  transaction and the gate is read on the current head. An unreadable PR is logged
  (`sched: reconcile: cannot read the PR of a post_merge task; the next pass reads again`), changes nothing and is
  not counted; the next pass reads again.
- A gating task whose last merge attempt ended in an error (a mark on the loop, cleared by the next merge or gate
  read) with no gate wait, gate turn, held merge, live activity lease or gate timer: the gate is read on the
  current PR head and the owner's go still stands, so a green head merges (`gating task idle after a merge error:
  gate read again`).
- A paused, failed or `needs_owner` task, or a queued task that waits on a failed or canceled task, without an open
  question: the owner gets the stuck question (`stopped task without an owner question: owner asked`).
- A late result (`late_result`, WD-10) of a `timed_out` or `rolled_over` run that no pass decided on:
  a run of the task with a higher number that has a result drops it (`late result superseded by a newer result,
  dropped: <run> (<kind>)`). Else, once the PR task is running with a live working or stalled current run, a late
  `done_pr` is copied to that run as its result, so the usual `result_reported` handling gates the PR, and a late
  `pushed` branch is sent to it as `nudge-late` (`late result adopted: <run> (<kind>)`). Any other kind, or a task
  of another shape, is kept as it is (`late result kept, not adopted: ...`). Each late result is decided once, by
  its `reconciled` event; until a live current run exists the pass looks again. No LLM call.
- A running task whose live run is `reported`, with no open question and a `late_result` newer than the run's last
  `result_reported` (SC-20): a late `done_pr` with its `pr` attr sends the run back to work (`run_state` to
  `working`, `late done_pr adopted`) and stores the PR as its result, so the usual `result_reported` handling gates
  it (`late result adopted: <run> (<kind>)`); any other kind raises the stuck question once (`late result of a
  reported run, owner asked: <run> (<kind>)`). Decided once, by its `reconciled` event.
- A `stall`, `worker_timeout` or `await` timer whose task has ended or whose latest run has ended or reported, and a
  gate timer of a task that is not gating and has no gate turn in flight: disarmed (`timer no longer needed:
  disarmed <kind>`). The `ci_hold` timer belongs to its hold and is left alone.

### Bounded repairs (WD-16)

The pass counts its repairs per task and reason (`unwatched`, `no_timers`, `no_gate`, `no_run`, `post_merge`,
`merge_error`) in the task's loop state
(`task_loop.repairs`, JSON), so a restart keeps the count. The wait after the n-th repair is 60 s, 2 min, 4 min
(`ReconcileBackoff`); a gap seen sooner is left for the next pass. Three repairs run (`ReconcileMaxRepairs`); when
the gap still stands after the third wait, the pass records `reconcile_loop` (reason code and count as detail),
moves the task to `needs_owner` with the usual stuck question in the same transaction, and counts
`fanin_reconcile_loops_total{reason}` (since the process started). Then the reason is marked looped and repaired no
more. A task event that is not `reconciled`, not `reconcile_loop` and not appended by the escalation itself
deletes the task's counts; the counts of a task that is no longer open are dropped.
- A stuck question whose task is no longer stuck: closed (`owner question no longer needed: closed`).

Any other open task is driven by its dependencies, a hold, the dispatcher, a start or picker in flight, or a
merge. A store read or write that fails fails the step and is retried after `RetryAfter`; nothing is repaired. A
failed owner ask or close is logged and tried again by the next pass.

### Driver invariant (WD-30, WD-31)

The repairs above fix gaps fanin knows. The invariant names the other side: every open task has a driver, and a
task without one is shown to the owner instead of left silent. After its repairs, the pass looks for the first
driver of each open task, in this order (`model.DriverKind`): an open owner question (`question`); a
`needs_owner`, `paused` or `failed` state, which the owner holds (`owner`); background work in flight: a live
lease, a gate turn, a PR read, a picker, a work save or a pending retry (`lease`); a live run that is starting,
working or stalled, its pane not gone (`run`); an armed timer of the task that the pass does not disarm, the
`state_budget` watchdog excepted, or a WD-16 repair waiting out its backoff (`timer`); a merge hold of a gating task
(`hold`); a green, ready verdict waiting for the go (`go`); a queued task's open `after` task (`dependency`); any
other queued task, which the start pass takes (`queue`). Queued tasks are thus always driven (their stalls are
WD-27 and WD-28), and so are the owner's states; a running, gating or `post_merge` task can be undriven. A task
another repair is already working on counts as driven, so it raises no second alarm.

A task without a driver counts in `fanin_tasks_without_driver` on that pass, together with the tasks that had a
gap. On the second pass in a row without a driver the pass appends one `undriven` event: its run is the task's
newest run, its attrs the repair, the task state and the run state, its detail what it found. The episode is the
store's: it is open while the newest `undriven` is newer than the newest `driven`, so a restart neither forgets it
nor flags it again. When a later pass finds a driver it appends one `driven` event (attr `driver`), which ends it.

The repair is the owner's to confirm; nothing adopts on its own yet. The pass names it: `take_report` for a running
task whose reported run has a late `done_pr` (the fanin-567 shape: the late result SC-20 kept, the pane still
live), `retry_gate` for a task whose newest run is reported with a `done_pr`, else `resume`. The owner runs it with
`fanin task repair <id>` (`POST /api/v1/tasks/{id}/repair`, no body): the owner service runs exactly the repair the
event named and appends `driven` (driver `repair`) in the same transaction. `take_report` stores the late
`done_pr` as the run's result and appends `gate_retried`, which gates it as any retried gate; `retry_gate` appends
`gate_retried` (a gating task moves back to running first); `resume` cancels the open run and queues the task. A
command and not an owner question, because an open question is itself a driver and would end the episode at once.
The service refuses (`owner.ErrHasDriver`, HTTP 409, the message naming the cause) when no episode is open, an open
question, a live lease or a driving timer exists, or the task's state or newest run moved since the flag.

The episode shows everywhere the owner looks: one high note (`State` `undriven`, relay of the event), the task's
`undriven` in the snapshot and its attention `undriven` (under "Needs you"; an open question still comes first),
`fanin why` code `undriven`, and the PR class: an undriven task's PR is parked with unpark `owner`, so it no
longer holds the active PR slot.

### Resource reaper (SW-6 to SW-11)

`launch` registers each resource of a run before it creates any (`run_dir`, then `worktree` and `local_branch` when
the task has a branch, then `pane`); a failed registration fails the start like a failed prepare and creates nothing
(SW-10). Locators: the path for `worktree`, `review_worktree` and `run_dir`, `<checkout>:<branch>` for
`local_branch` (git refuses `:` in a branch name), the agent name for `pane`. The review registers its own
`review_worktree` (`internal/review`).

At the end of each full pass the reaper reads the open resources of every project and tries no more than
`ReapPerPass` (16) due removals per pass, across all projects: first the ones never tried, panes and review worktrees
first, then the failed ones by id, starting after the last failed one tried, so failing rows rotate and never starve a
later due resource (SW-8). A resource is due when its task is `done` or `canceled`
(a `run_dir` only `RunDirRetain`, 7 days, after the task's last change), when its task is `failed` and it is a `pane` or `review_worktree` (a requeue keeps the branch and its tree), or
when it is a `pane` or `review_worktree` of an ended run that is not the task's latest. A due resource is removed
(`removeTree` over `worktree.Maker.Remove`, `RemoveDetached`, `DeleteBranch`; `RunFiles.RemoveRunDir`, `Runtime.Stop`) and released;
one that is already gone, or a pane of a run without a stored pane, counts as removed. A dirty worktree, or a branch
still checked out there, keeps `last_error` `dirty` and appends one `resource_kept` event when it turns dirty (SW-9).
Any other failure sets `last_error`, logs a warning and is tried again next pass (SW-8). A store read error ends the
reaper for that pass; the reconcile pass itself never fails on it.

`Deps.Reap` (`*ReapTrigger`) lets `POST /api/v1/reap` ask for a pass: the loop sets `reconcileAt` to zero, so the
next step runs the full reconcile pass and with it the reaper (SW-16). `Remover` is the same removal for the merge
cleanup and the review's leftover guard (SW-12, SW-13); `Deps.Cleaner.Cleanup` takes the task id for it.

The scheduler test harness checks the same invariant after every step, just before the loop blocks: a step that
failed, left store events unread or saw a commit while the check read is skipped. A non-terminal task without a
driver, a running task with a slot but no run or picker, or an open question that names no open task (nor the fix
task of a live CI hold) fails the test. A stale timer is no violation: it is disarmed when it fires.

The harness also holds each fired timer to progress. The loop logs `sched: timer fired` (debug) per due timer;
after a step with such a line the store must show an event other than `reconciled`, a task state change, a lease
start or a question, else the test fails with `timer <kind> fired without progress`. The exceptions are explicit:
a stall timer that only re-arms logs `stall spared: <reason>`, a worker-timeout timer `worker timeout spared`; a
timer whose run ended or reported, or whose ci hold is gone, only disarms; an await timer looks again; a ci hold
timer starts a base read; a gate timer finds a read or the task's own merge in flight. A chain test
runs each scenario chain once uninterrupted and once with the scheduler rebuilt on the same store after every
step, and expects the same tasks, runs, open questions and merges. It restarts only when no run is starting: a
stop inside a spawn is recovered on the next start (SP-20).

## Cancel (OA-8)

The owner's cancel ends the task and its open run `canceled` in one transaction and logs `task_cancelled` last
(see [owner](owner.md)). On that event the loop drops the task's held merge, standing go and review head, closes
the pane of its latest run (`Runtime.Stop`; a failure logs that it must be closed by hand) and releases a merge lock
the task still holds, unless a merge of it is in flight. The slot is free at once, because `load` skips terminal
tasks. A merge that takes the lock after the cancel finds the task out of `gating`, logs `MergeDroppedLog` and
merges nothing. A gate read, review, pre-go check or merge that ends after the cancel records nothing; a merge
error is still logged. A worker that starts after its run was cancelled has its pane closed and is not watched;
one whose start fails leaves the run `canceled`. The cancel (and a resume) also cancels the context of a start still
in flight, so a runtime that retries the spawn stops at once (SP-20).

## Run end and reaper (WD-22, WD-23)

A task that enters `done` or `canceled`, on any path, ends each of its runs that is not terminal (`starting`,
`working`, `stalled`, `reported`) as `canceled` with the detail `task <state>`, inside `store.Tx.SetTaskState`, so
the task and its runs change in one transaction. A cancel closes the pane of every run of the task whose worker is
still live, not only the latest.

Every worker close (`closePane`, the merge end, the analysis end, a handover's old run) goes through
`Runtime.Stop`; a successful one writes `worker.closed` into the run directory (`runs/<run-id>/`) on the loop,
releases the run's `pane` resource and logs `WorkerClosedLog`. A failed close logs `paneCloseByHand` with the run id and writes nothing. A close in flight
is held in `closing` and never started twice.

The reaper runs in every reconciliation pass (the first step after start, then every `ReconcileEvery`). It lists
the live workers by run directory, `mcp.json` without `worker.closed`, never by process name. For each one whose
start or close is not in flight it reads the run and task: a run that is terminal, or whose task is done or
canceled, has an open run ended `canceled` (`ended by the reaper: task <state>`) and its worker closed; a run
without a pane is only marked. A run whose `pane` resource is still open has its run ended here, but its pane is
left to the resource reaper, which skips a pane whose close is in flight and marks `worker.closed` after its own
successful stop, so no pane is closed twice. A failed close is retried at the next pass. The active run of a running
task is never touched.

## Reconfigure (CR-5 to CR-8, CR-11)

`Reconfigure(ctx, cfg)` posts the new config onto the loop and answers once the loop took or refused it, so the
scheduler's state is still touched by `Run`'s goroutine only. A `ctx` that ends before the loop takes the config
returns its error and changes nothing; so does a loop that takes no config within `Deps.ReloadWait` (default
`ReloadWait`, 30 s, on the injected clock), refused as `ErrLoopBusy` "scheduler busy, reload not applied" (CR-11); once the loop has it, the caller waits for the loop's answer, so the
reload and the scheduler never disagree about the config. On the loop:

- every project that leaves or enters must be idle: no task past `queued`, no slot taken and no picker in flight.
  One with a live task refuses the whole config as `ErrLiveTasks`, and nothing changes (CR-5, CR-8). A new
  `loop: fanin` project on a remote host is `ErrRemoteHost`.
- a project that leaves drops its cursor, error hold and stall state; its queued tasks stay queued in the store and
  are picked up again when the project returns. A project that enters gets its stored event cursor (or the newest
  event) and its CI holds armed, so the next step drives it.
- the config and the project list are swapped whole; the next step reads every limit from the new config. A lowered
  `max_parallel` or PR limit stops no worker and starts none until the live runs are below it (CR-6); a raised one
  spawns queued tasks on the next step (CR-7). Running runs keep the worker, model and timers they started with.

## Restart (SP-10, SP-11, SP-18, SP-20)

The decision to resume from store rows: [ADR-0017](../adr/0017-restart-resumption-from-store-rows.md).

`Run` first resumes every non-ended latest run of a scheduled project:

- A run with a stored agent and pane is observed again with its stored handle. Its missing timers are armed again
  and no worker is started.
- A run in `starting` without a stored pane never got a worker: nothing is left to finish that spawn. It ends
  `failed` (`never started: <agent> had no terminal when fanind restarted`), its task goes back to `queued` and the
  dispatcher spawns it again (SP-20). A failing second spawn fails the task as in SP-8.
- Any other run without a stored pane (a corrupt row) has unknown status. It keeps its slot, nothing is started or observed for it, and it is logged as `status of <agent>
  unknown, no second worker started`.

A stop by ctx is never a task failure:

- a task whose picker is still running stays queued;
- a run whose start is still running stays starting;
- a live run stays as it is.

### Restart at any time (RP-1 to RP-7, DP-5)

fanind may be restarted at any time; a deploy drains first (`fanin drain`) and waits only for what `fanin deploy
ready` names: besides the phases below, every activity lease (a gate read, review, pre-go check, picker, plan or
merge with its hook) and every `fanin_verify` in flight, one reason each (DP-6). The restart changes
nothing of the following, because every piece of it is a store row or a terminal that outlives the daemon:

- **Live runs** keep their terminal (RP-1). The stored handle is observed again, no second worker is spawned and no
  `name_taken` run appears; `fanin deploy ready` lists a `starting` run, whose spawn is the one thing in flight that
  cannot be adopted (SP-20, DP-5).
- **Timers** (`stall`, `timeout`, `await`, `ci_hold`, the gate's `wait` and `poll`) keep their due times; only
  missing ones are armed again (RP-1). The footer-wait ladder keeps its step (RP-2): an `await` timer that fires
  before the adopted worker's status was read again looks again one FooterWait later instead of ending the step,
  and the idle status hc re-emits on re-observe counts no second wait while an `await` timer is armed.
- **Open questions** stay open and are not asked again (RP-3): the re-emitted dialog maps to the same question, and
  the owner's answer still reaches the pane.
- **Gates** resume where they were (RP-4): a `wait` on pending CI fires at its stored due time and the restart is
  never a red. A review in flight applies the verdict it left or runs again (RP-5, RP-21 to RP-23). The gate's PR
  read, the head read, delivery and the pre-go check are run
  again, which is safe because each is idempotent.
- **A merge in flight** is finished once, never lost or run twice (RP-6): `Merging` in the loop state resumes the
  merge, which reads the PR first and only runs the post-merge hook when the PR is already merged (`mergedBefore`).
  The `fanin deploy ready` check still names a live project lock and a task in `post_merge`, because the forge call
  or the hook itself is cut off by the restart and only redone, not resumed.
- **Events committed while fanind was down** are applied once when it comes back (RP-7): a result row stored meanwhile
  gates once and merges once.

### Drain (RP-16 to RP-20, RP-41 to RP-43)

`Deps.Drain` is the drain switch fanind's API and scheduler share (`internal/drain`); nil never drains.
`drain.Start` (`POST /api/v1/drain`, `fanin drain`) drains without stopping; `drain.Stop` (fanind's stop signal)
drains and then ends `Run`.

- `drain.Cancel` (`POST /api/v1/drain/cancel`, `fanin drain --cancel`; DP-13) ends a drain that `Start` began and
  answers `drain.ErrStopping` after a `Stop`. The loop reads `Started()` afresh while not draining and wakes on
  `Resumed()`, so held work starts at once and a later drain records `drain_started` again.
- On the first of either the loop records one `drain_started` daemon event (no project, no task).
- In drain the dispatcher spawns nothing, and `takeLease` refuses every new lease but a gate read's and a merge's
  (`model.LeaseKind.GoesOnInDrain`) and PR hygiene every reported head with `drain.ErrDraining`, counted and logged
  as `sched: draining, background work not started`, so no PR hygiene, review, verify, pre-go check, pick, plan or
  triage starts (RP-16). Gate reads and merges go on: they are short and a restart cannot leave them half-done, so a
  drain never freezes a green PR (RP-41). After `Stop` they are refused too, so the stop ends once what is in flight
  did. A red gate's worker round (a fix, conflict, verify, review or re-gate nudge) waits in `awaitSlot` while
  draining: the gate is read again every `SlotRepoll` and the round starts on the first red read after the drain
  (RP-42).
- The reconciliation pass starts a stranded gate read first and records `reconciled` only once it started; a
  refused lease (`drain.ErrDraining`, `store.ErrLeaseHeld`) records nothing, counts no repair and ends only that
  task's repairs, not the pass (RP-43). An event whose handler is refused holds its project without counting a failure or quarantining it: its
  cursor stays, so the event is applied again after the restart.
- Activities in flight run to completion or to their lease and post their results as usual.
- After `Stop`, `Run` returns nil once no lease and no spawn is in flight (RP-17). `drain_timeout` (default 40m,
  validated below `config.StopTimeout`, the unit's `TimeoutStopSec`) bounds the wait on the injected clock: on
  expiry every activity left is recorded as an `activity_cut` daemon event (`<kind> <subject> cut by the drain
  deadline`, with its task) and cancelled, its lease left for the next start to drop; the loop then returns (RP-18). A cut activity is not
  resumed: the next start runs it again from the loop state, as after a crash.

### Deploy drain (DP-17 to DP-19)

`fanin deploy drain --for` stores one `deploy_drain` row (start, deadline; migration 0062) through `owner.DeployDrain`
and appends `drain_started`. `syncDeployDrain` reads it at the start of each loop step, after the timers: at the
deadline it appends `drain_ended` (`expired`) and clears `deployDrainUntil`; an unreadable row fails the step. While
`deployDrainUntil` is set the step skips `resumeExpired` (FP-13), `dispatch` and `autoAnswerDue`, and `nextWake`
leaves out the pause end and the auto-answer grace and wakes at the deadline instead. Events, leases (gate read,
review, merge) and running workers are untouched, unlike the in-memory drain above, which refuses leases. The
state is in the store, so a restart keeps it; it never changes `fanin deploy ready`.

### Activity leases (WD-9)

Why leases and a level-triggered pass: [ADR-0016](../adr/0016-activity-leases-and-the-reconcile-pass.md).

Every background activity holds a row in the store's `leases` table while it runs, one per task and kind:
`gate_read` (a gate turn), `review` (fanin's review run), `pre_go` (the pre-go check), `pick` (the picker), `plan`
(a plan run), `merge` (a merge with its hook) and `triage` (a failure triage, TR-1). There is no in-memory flag for a review, pre-go check or merge in
flight; the lease is the flag, and a second activity of the same kind waits for it to end. A lease expires after
the activity's own limit plus `LeaseSlack` (10 min): the review timeout (`review_timeout`, default 30 min),
`hook.PreGoTimeout`, `pick.DefaultTimeout`, `plan.DefaultTimeout`, `triage.DefaultTimeout`, the merge's `merge.lock_wait` plus its
`post_merge_hook_timeout` (default 30 min), and `LeaseSlack` alone for a gate read.

The activity runs under a ctx that ends with its lease. When it returns, the loop ends the lease by its token
before it applies the result. A lease that ended before, by expiry or by a restart, drops the result with a
warning (`background work returned after its lease ended, result dropped`). An unwritable lease starts nothing and
fails the step; an unreadable one is an error, never a verdict. A gate read whose lease or follow-up step fails
keeps the task's gate wait, so the next reconciliation pass reads the gate again and retries the step.

The reconciliation pass ends each expired lease of a scheduled project with a `reconciled` event, reason
`activity lease expired: <kind>`, in the same transaction, cancels the activity's ctx and restarts or reports it.
A restart or report that fails fails the step, and the next pass retries it before it looks at the leases:

- `gate_read`: the gate is read again while the task gates and its merge is not in flight.
- `review`: the run counts as a failed review run on its head; the gate retries it after `gate.RetryInterval`, and
  the `ReviewAttempts`-th failure asks the owner.
- `pre_go`: while its run still gates, the check runs again after a backoff of 1, 2 and 4 min
  (`sched.RetryBackoff`), for at most `merge.retry_attempts` (default 3), each retry a `merge_retried` event
  (attrs `attempt`, `reason=pre_go_lease`). After that the owner is asked with
  `pre-go check #<n>: sched: background work ran past its lease`; nothing merges (MG-22).
- `pick`: the task spawns without a hint, as after a failed pick (PK-4).
- `plan`: a queued plan task ends failed with `plan failed: sched: background work ran past its lease`.
- `merge`: while its run still gates, the merge runs again after the same backoff and limit
  (`reason=merge_lease`). The retry reads the PR first: a merged PR is recorded once and never merged again, an
  unreadable one is an error, never a verdict. After the last attempt, and for a task already past its merge
  record (`post_merge`), the owner is asked with `ERROR #<n>: sched: background work ran past its lease`. The
  merge lock is not released; it frees when its own lease ends, since the merge may still be running (MG-22).

An expiry the store cannot record fails the step and reports nothing until a later pass records it. At start,
`Run` deletes the leases of its scheduled projects: their activities died with the process before, and the loop
state brings each back. A `review` and a `merge` lease name a result file (`leases.result`), which is kept for
the start to act on (RP-21 to RP-25):

- The review writes `<run dir>/review-<head>.json` atomically (run id, PR, head, verdict, findings, blockers,
  description) once `Reviewer.Review` returns, before it reports to the loop. After `resume`, a file of the leased
  run, PR and head with verdict `ready` or `not_ready` applies once through the same path as a live verdict
  (`review_result`, re-gate). No file: `Reviewer.Clear` removes the review worktree (the `clearLeftover` code) and
  the review runs again on the same head at once. A file that cannot be read or is not that review's verdict is
  no verdict: one `review_failed` event `review result file unreadable, the review runs again: <err>` (not
  counted against `ReviewAttempts`), the worktree is cleared and the review runs again (RP-23).
- The hook writes `<run dir>/hook-<pr>.json` (`exit_code`, `finished_at`, `last_line` on a failure) atomically
  when it ends; the forge gives no merge sha, so the PR names it. A write that fails is logged and the end is still
  recorded. A `post_merge` task whose `hook_started` has no end reads it: exit 0 lifts the running hold and records
  `hook_finished`, any other exit keeps the hold as `hook failed: <last line>` and records `hook_failed` with a
  note, each once, through `hook.Record`, the code of the live end (RP-24). No file or a malformed one keeps the
  cut-off handling below (RP-25).

The arbiter's `review` lease and every other kind name no result file and are only deleted.

### Loop state (SP-18)

A restart at any moment changes no task: each task ends as it would have without the restart, and no second
worker, review, merge or hook starts. The loop writes what it keeps of a task to its `task_loop` row whenever it
changes: in the transaction of the transition it belongs to (a review's end, a run sent back to work, a merged
task's end), after each step and before a merge starts. A green verdict keeps the read's row until the merge it
starts is recorded, so a stop between the two reads the gate again. A held merge is recorded off the loop with
its `merge_held` event; its phase says `merging` until the loop takes the end, so a restart in between runs the merge
again, which finds the hold again. The row holds:

- the gate state (`gate.State`: waits used, read errors, polls) and the gate phase, `reading` while a gate turn is
  in flight and `checking` while the pre-go check runs;
- the head fanin's review last posted on (`review_head`), and the failed review runs on one head
  (`review_fail_head`, `review_fails`);
- a held merge, a standing go, and `merging` while a merge is in flight;
- under `merge.policy: go`, the head of the ready verdict (`ready_head`) and the head the go was for (`go_head`).

A held merge and a merge in flight have no column of their own: the task's stored phase keeps them (`merge_locked`,
`merging`) and every read of the row gives them back from it (RP-52). The `merging` flag is set whenever this
process holds or retries the task's merge, so a `merge` lease alone makes no `merging` phase in `gating`; a stale
one is dropped at the start before the resume, as before. The held merge's detail is kept on its `merge_held` event
only; nothing read it back.

### What the loop keeps, and where (RP-52)

The stored phase is derived from the loop's own state, so a field can only fold into it when the phase gives it
back exactly (step 3 of 3, arch review E07). Of the `task_loop` loop columns:

| Column | Kind | Why |
|---|---|---|
| `merging`, `held` | derived from the phase | dropped by 0103: `merging` and `merge_locked` are the two flags one to one |
| `gate_phase` | fact | `reading` or `checking` gives `gate_wait_ci`, `waiting_go` or `gate_ready`, phases a stored gate wait or a standing go give too, and the resume of each differs by it (a first read or a read now) |
| `go_stands` | fact | gives `gate_ready` with a ready head and `gate_wait_ci` without, both also given by other inputs; the loop's `goAgain` restores from it |
| `gate_state` | fact | the gate's waits, read errors and polls (JSON) |
| `review_head`, `ready_head`, `go_head`, `gated_head`, `review_fail_head`, `review_fails`, `repairs` | fact | heads and counters |

No map field of `Scheduler` mirrors the phase: the phase is written from them at each flush, so a phase lookup would
read a value one flush old within the step and a store read per check. Each one is one of:

- the in-process source of a loop column or the phase: `held`, `goAgain`, `busy`, `gates`, `readyHead`, `goHead`,
  `reviewed`, `reviewFails`, `repairs`, `inflight` (and `heads.gated`, the retries, outside the struct);
- a fact the phase does not hold, a head, count, outage or marker of work this process runs off the loop: `errHold`,
  `watched`, `spawning`, `closing`, `saving`, `salvaging`, `picking`, `headReads`, `netDown`, `hygieneDown`,
  `filesReads`, `slotWaits`, `drainHeld`, `mergeErr`, `prReading`, `stuckReads`, `policyRefused`, `scopeChecked`,
  `unreported`, `hookResults`, `nudgedReview`, `descReview`, `descOnly`, `accepting`, `catchingUp`, `reviewDrain`,
  `verified`, `verifyFails`, `verifyOut`, `verifyWaits`, `quiet`, `ciReading`, `ciUnread`, `releaseReading`,
  `sharedReds`, `outageReading`, `baseReading`, `baseUnread`, `autoRefused`, `gateSince`, `sweepErr`, `stalled`,
  `stallCause`, `deadlocked`, `fixBlocked`;
- a cache rebuilt after a start: `saved` (the loop rows), `cursors` and `savedCursors` (the event
  cursors), `stopped` (`Store.Stopped`), `changed` (the PR files, read from the forge again).

### Decision facts (RP-29 to RP-31, GH-62, GH-63)

The gate and review steps read no event log: the facts they decide on live in the task's `task_loop` row
(`store.DecisionFacts`), which `Tx.AppendEvent` updates in the transaction of the event each comes from, so a
pruned or long log changes no decision:

| Fact | From | Read by |
|---|---|---|
| the newest gate verdict (`verdict_seq`, `verdict_detail`, `verdict_at`) | `gate_verdict` | `latestVerdict`, the stall check (MG-16) |
| the review round count (`review_rounds`) | `review_result` | `reviewEnd`: the next round is the count plus one |
| the nudges per template name (`nudges`) | `worker_nudged` | `nudgesOf`, every nudge cap |
| the runs that reported since the task's last move (`reported_runs`, cleared by `task_state`) | `result_reported` | `takeLatePR` (OC-19, OA-51) |

An unknown task has no facts, as its log has no events. A known task without a row is an error wrapping
`store.ErrNotFound`, never a default decision (GH-63): no verdict, nudge count, round or late PR is guessed.

The handover and the restart read no event log either (RP-32 to RP-36). Their task facts live in the same row,
their run facts in the run's `runs` row (`store.RunDecisionFacts`):

| Fact | From | Read by |
|---|---|---|
| the newest result or gate retry (`asked_seq`) | `result_reported`, `gate_retried` | `readCutOff`: a gate read cut off when it is newer than `verdict_seq` |
| the newest go and the head it named (`go_seq`, `owner_go_head`) | `owner_go` | `goWhileDown`: applied for that head when newer than `verdict_seq` and not past the event cursor (MG-12, RP-51) |
| the merged head, the hook starts since it and the last hook event with its detail (`merged_head`, `hook_starts`, `hook_status`, `hook_detail`; reset by `merged`) | `merged`, `hook_started`, `hook_finished`, `hook_failed` | `resumePostMerge` (RP-24, RP-26) |
| the running and the last failed verify step (`verify_step`, `failed_step`, `failed_outcome`; cleared by a pass) | verify `progress` notes | the handover's last failing step |
| the newest `store.RunErrorsKept` (5) run errors (`run_errors`, JSON) | `run_state` with a `model.RunErrorDetails` prefix | the handover's last errors |
| per run: the newest result and run state (`result_seq`, `state_seq`) and the newest progress detail (`progress`) | `result_reported`, `run_state`, `progress` | `resumeResult`, the handover's state |
| per run: the newest verify outcome (`verify_outcome`) | verify `progress` notes | `verifyPassed`, the Stop judge (AW-56) |

Migration 0071 backfilled them once from the events; a restart on backfilled columns resumes as before (RP-33).
A progress event whose verify attrs are invalid is refused with `model.ErrInvalidAttrs` (EA-11). A run without a
row is `store.ErrNotFound`.

A stop by ctx writes nothing, so the row keeps what was in flight.

### Resume by task phase (RP-49 to RP-51)

After the run resume, `Run` resumes every open task of a scheduled project by its stored phase (`tasks.phase`, see
[model](model.md#task-phases)) and the rows that phase names: its `task_loop` row, its armed timers and, for a
gating task, its runs (the last PR) and decision facts. The phase dispatch and every gating and post_merge
resume read no event log; only the `waiting_owner` recovery reads the detail of the task's last `task_state` (AW-57). `Run` installs the phaser on
the store first and backfills every task without a phase, before it reads the cursors; an unwritable backfill ends
`Run` with an error (RP-45 to RP-48). The start then drops the leases of the process before, which writes the phase again, so a
`gate_review` or `merge_hook` phase is stored as what the loop row gives without the lease; the review and the hook
are resumed from their result files (see Activity leases).

Each task first gets its loop state back (gate state, review head, standing go, ready and go heads, gated head,
repairs, failed review runs). The phase is read with the task's state (`Store.TaskPhases`), so a move by the run
resume (SP-20) counts. A task without a stored phase (a store the phaser never ran on) resumes by the phase
`DerivePhase` gives for its row and loop state. A stored phase that belongs to another state, or one that is not a
`model.TaskPhase`, fails the start (`sched.ErrPhaseMismatch`, `store.ErrCorrupt`): it is never guessed. Then the
phase's resume function (`phaseResumes`, one per phase) names the next action:

- `backlog`, `queued`, `starting`, `paused`, `done`, `failed`, `canceled` (`resumeIdle`): nothing. A `starting`
  task's picker died with the process; the dispatcher picks it again.
- `working`, `gate_fix` (`resumeWorking`, `resumeGateFix`): the task keeps its run (SP-10); a latest run whose result
  the loop did not take is taken again as if just reported: the run is `reported`, or its `result_reported` is newer
  than its last `run_state` (the result came while fanind was down, or a stop cut off its head read, delivery or
  analysis close); an opencode delivery opens or reuses its PR. A result after the project's cursor is replayed by
  the first step instead (FP-10).
- `waiting_owner` (`resumeWaitingOwner`): a task blocked as "no status" whose live run stored a done_pr goes back to
  running and is gated (AW-57); one whose tail shows the usage limit is held until the reset (GH-70).
- `merging` (`resumeMerging`): the stale merge lock of the task is released and the merge runs again. It reads the
  PR first: a `MERGED` PR is the daemon's own merge, so the merge is recorded and the hook runs, never the
  closed-PR RED path. An open PR merges as after a wait for the lock, with a re-gate. An unreadable PR goes to the
  owner as `ERROR #<n>: merge state unreadable after a restart: <err>`.
- `merge_locked` (`resumeMergeLocked`): the merge stays held with its re-gate; a hold that was lifted while fanind
  was down starts it again at once.
- `pr_open` (`resumePROpen`), and `waiting_go` with neither a gate state nor a read in flight: a first read. When
  no `gate_verdict` follows the task's latest `result_reported` or `gate_retried` (`asked_seq` newer than
  `verdict_seq`) and no gate timer is armed, the stop cut off the first gate read before the loop stored its phase:
  the gate is read again. Otherwise an `owner_go` newer than the last verdict was given while fanind was down and
  before the project's event cursor: it is applied now for the head its facts kept (`owner_go_head`, RP-51; MG-12),
  so a go for an older head is refused as live. A go after the cursor is replayed by the first step instead (FP-10).
- `gate_wait_ci`, `gate_ready`, `gate_review`, `waiting_go` (`resumeGateWaitCI`, `resumeGateReady`,
  `resumeGateReview`, `resumeWaitingGo`): with neither a read in flight (`reading`, `checking`), a gate state nor a
  standing go, a first read as above. Else, with an armed gate timer, the timer reads next and nothing starts: a
  `wait` on pending CI fires at its stored due time, the waits used and the timeout stay. Without one the gate is
  read now, on the task's last PR and its current head, never waiting again on a stored `WaitEnds`; the turn a stop
  cut off is lost, and the line `sched: gate resumed` names the phase. A review in flight is applied or run again
  from its result file (see Activity leases); a head whose review was posted is not reviewed again, and the failed
  runs counted on the head stay counted, so the cap hands the task to the owner on the same run as without the
  restart.
- `merge_hook`, `post_merge` (`resumeMergeHook`, `resumePostMergePhase`): the hook facts since the task's last
  `merged` decide. A `hook_finished` ends the task `merged #<n>`, a `hook_failed` ends it
  `ERROR #<n>: <hook_failed detail>`. A `hook_started` without an end applies the hook's result file once when it
  has one (RP-24). Without one it is a hook cut off by the stop. With `hook.retry` true (the default), one
  `hook_started` since the `merged` and the merged head recorded on the `merged` event, the stale merge lock is
  released and the hook runs once more under the lock with `FANIN_HOOK_ATTEMPT=2`, the same `FANIN_HOOK_RUN_ID` and
  the running hold kept; its end is recorded like a live one (RP-26). Otherwise it is not run again: a second cut, a
  malformed result file, `hook.retry: false` or a merge recorded without its head. Its running hold and the task's
  merge lock stay as they are (MG-5); the lock frees when its lease ends. The hook is recorded as `hook_failed` and
  the task ends `ERROR #<n>: post-merge hook cut off by a fanind restart; the deploy state is unknown; <held> held
  for all slots until 'fanin hold lift <id>'` with a note. A hold the owner lifted meanwhile ends the task
  `merged #<n>`. Without `hook_started` the stale lock is released and the hook runs under the lock; an empty
  `post_merge_hook` ends the task at once.

A gating phase whose runs name no done_pr PR is ungated first, whatever the phase: a blocked result asks the owner,
any other result blocks the task, no result reads the gate of the task's own PR. Every gating task leaves resume
with an armed gate timer, a hold, a merge in progress, a go, or a gate turn started (SP-18). Each phase resumes to
the same action the case analysis by state and loop state gave before the phase was stored (RP-50).

The store refuses a phase change the transition table does not list: the write fails with
`model.ErrPhaseTransition`, nothing of its transaction is kept, and the step fails like any store error, retried and
in the end quarantined (RP-49).

## Limits

- `loop: fanin` is refused on a project whose host is not local (`ErrRemoteHost`). Set `loop: bash` there until
  remote hosts are scheduled. The config validator refuses it first (`config.ErrInvalid`, rule
  `loop-fanin-local-host`, CR-16), so a validate, a start and a reload fail before the scheduler sees it;
  `ErrRemoteHost` stays as the scheduler's own guard.
- Picker reservations and the stopped state after a consumed pause are held in memory. A restart re-derives them
  from the store: a queued task picks again, and a project with an unconsumed pause consumes it again.
- An activity that ignores its ctx past its lease keeps running until it returns; its result is dropped.
- A restart loses at most the head read, delivery, gate turn, pre-go check or review in flight; each is read or run
  again. The CI fix nudges of a stop between the merge record and the nudges, and the owner note of a hook that
  failed just before the stop are not resumed.
- A plain idle status (no background footer) re-emitted on re-observe right after a `continue` nudge climbs to the
  next ladder step one FooterWait early; the footer wait itself is restart-safe (RP-2).

## Open

- The permission mode is not set where the spawn writes the run's settings (`internal/sched/files.go` only writes the
  deny list, the allowlist and the hooks): the herdr and hc adapters pass `--permission-mode auto` on the command
  line ([ADR-0019](../adr/0019-workers-in-permission-mode-auto.md)).
- The MCP config path of a remote worker and a forge seam for the picker request.
- The sandbox review takes its model from `review_model` only; the LLM policy's `cloud-fallback` model is not
  read by fanind yet.
- opencode workers report no usage, so only `fix_rounds_per_run` limits their runs.
- A pending pause does not stop a handover; the fresh run continues the task.
- The CI hold counts every check on the base head as required; fanin reads no branch protection.
- AP-32b: the forge's auto-merge and the wait for `MERGED`, the go as the commit status `fanin/owner-go`,
  remote git through the host runner (FP-4). Until then a green PR merges through `Deps.Merger` ([ADR-0014](../adr/0014-fanin-merges-green-prs-itself.md)), and without one it stays gating.
- After a merge the pane closes, then `Deps.Cleaner` (`internal/cleanup`) deletes the PR's head branch on the forge,
  removes the worktree that has it checked out, prunes, deletes the local branch and prunes the remote (MG-7). A
  branch, worktree or pane that is already gone counts as done; any other failed step is logged as `CleanupFailed`
  and never changes the merge record. A dirty worktree stays, with its local branch; the reaper keeps
  it registered with `last_error` `dirty`, reports it once as `resource_kept` (SW-9) and removes it once it is
  clean. A follow-up that adopts the branch meanwhile fails with `ErrDirty` (SP-19). The fast-forward of a clean
  checkout on the base is not done yet.

A new ci-hold fix task reads the failed run of the red base head through `BaseFailLogs.FailedLogOn` (optional on `Deps.FailLog`) and carries the rendered digest (GH-38) in its prompt and up to 3 test names in its title; without the reader the task is as before.
