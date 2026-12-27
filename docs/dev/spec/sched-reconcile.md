# Scheduler: reconcile, stuck tasks and run end

Resume and release, stuck tasks, scope answers, the reconciliation pass and its repairs, the resource reaper, cancel, run end and reconfigure (component `Reconciler`). Index and shared context: [sched](sched.md).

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

Each step also (decision: [ADR-0018](../adr/0018-automatic-owner-answers-and-workers-never-ask.md)) calls `Questions.AutoAnswer` for the open `stuck` questions of projects whose stored [policy](autopilot.md#owner-settings) is `autopilot` and whose
`auto_answer_grace` has passed since they were asked (OA-23); the loop wakes at the earliest such time. An
`owner.ErrAutoRefused` leaves the question to the owner and the loop does not offer it again until it restarts
(OA-25). The scheduler filters by no cause or class: every such question is offered once its grace period has passed,
and `AutoAnswer` refuses what the [autopilot class table](autopilot.md#classes) or a limit leaves to the owner,
logging `auto_refused` once.
Every move into an owner wait names a [stop cause](autopilot.md#stop-causes): `askOwnerErr` asks `transient` when
`forge.Transient(err)` and else the cause its site passes, and the `task_state` into the wait carries the
`stop_cause` attr that the stuck question copies. A repeated red (GH-32, GH-33) asks through `askRepeatedRed`: the detail adds the failing tests and first
assertion lines of the failed log and names a failed diagnosis run, capped at `model.FieldCap` characters with the
assertion lines cut first, and a test failure inside the task's
`allowed_paths` sets the `resume` attr, so the question recommends `resume` (GH-53). Any other failure fails the step. The policy `ask` offers nothing (OA-26), and neither does a policy that does not read (AU-25). A question whose task
holds a suspect wait (a hold or fix park) is neither answered nor timed: the lift moves the task on (OA-50).

A `gate_retried` event (the owner's `retry gate`, OA-17) gates the reported run's PR again, as its
`result_reported` would. When the newest run has no result, or reported a block the owner answered, it reads the head of
the task's own PR (`gateRetried`, MG-41); a run still at work counts as reported first, as after a head move. A `task_marked_done` event (`mark done`) drops the loop's state of the task and closes the
pane of the run it ended, as `task_resumed` does.

## Scope question answers (SC-6, SC-17, SC-19)

A run may wait on several questions at once (fanind's scope question, a worker tool question, a permission prompt)
and the owner answers them in any order. The scheduler acts on the scope answer once the task is `running` again
and the run is still `reported`: on the run's newest answered scope question whose `question_answered` event is newer
than the run's last `result_reported`, whatever question was answered last. `Widen allowed_paths` on a `blocked`
run sends it back to work with a `run_state` event: a `done_pr` the worker reported while the run still waited
(a `late_result` with its `pr` attr) becomes the run's result and is gated, else the worker gets
`nudge-scope-widened`. Its next `fanin_report` is an ordinary `result_reported`. `Leave as is` never sends the run
back: a `blocked` run goes to the stuck question, a `done_pr` is gated with `fanin/scope` red (SC-6). A question superseded by
`scope_mode: advise` (`model.ScopeHinted`) resumes a `blocked` run with `nudge-scope-hint` and posts `fanin/scope` again for a
`done_pr` (SC-60).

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
  read again`). The PR is the task's own (`tasks.pr`, MG-42) once a run reported a `done_pr`, so a later run without a
  result neither strands the task nor leaves a fired gate timer without a read. A task with no such result is
  never left silent, when its gate timer fires or after a restart (SP-21): when a run reported `pushed` or the newest
  has no result, the gate of the task's own PR is read (MG-40). Without such a PR a latest `blocked` result asks the
  owner with the worker's text, any other kind blocks the task, and no result asks the owner; the gate state is dropped on each exit but the read. A ready verdict that waits for the owner's go has no gate wait and is left alone.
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
- A gating task in the same position (SC-40), e.g. a run that reported `blocked` and whose PR head moved the task into
  the gate: a late `done_pr` for the task's own PR (`tasks.pr`) is adopted in the same way, once, and the gate goes
  on. One that names another PR, or none, is never adopted: the task goes to `needs_owner` with one question that names
  both PRs, and nothing merges. Any other kind changes nothing and records nothing. While the task has an open question,
  or a gate read, review, check or merge in flight, the late result waits for a later pass.
- A `stall`, `worker_timeout` or `await` timer whose task has ended or whose latest run has ended or reported, and a
  gate timer of a task that is not gating and has no gate turn in flight: disarmed (`timer no longer needed:
  disarmed <kind>`). The `ci_hold` timer belongs to its hold and is left alone.

Before the pass closes leftover workers it starts the salvage a cancelled task still owes (`resumeSalvages`, SP-42, see
[sched-dispatch](sched-dispatch.md#spawn)); that records no `reconciled` event, the salvage records its own end.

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
lease, a gate turn, a PR read, a step from a new head to its gate, a picker, a work save or a pending retry (`lease`);
a verify of the reported run in flight (`verify`); a drain that the next step of a reported or gating task waits for,
until `drain_timeout` (`drain`; it ends no `undriven` episode already open); a live run that is starting, working or
stalled, or a reported one whose agent is still seen at work (WD-37), its pane not gone (`run`); an armed timer of the
task that the pass does not disarm, the `state_budget` watchdog excepted, or a WD-16 repair waiting out its backoff
(`timer`); a merge hold of a gating task (`hold`); a green, ready verdict waiting for the go (`go`); a queued
task's open `after` task (`dependency`); any other queued task, which the start pass takes (`queue`); a `backlog`
task, parked until the owner promotes it, its planned milestone starts or the backlog pull queues it (CH-118)
(`backlog`). Queued tasks are thus always
driven (their stalls are WD-27 and WD-28), and so are backlog tasks and the owner's states; a running, gating or
`post_merge` task can be undriven. A task another repair is already working on counts as driven, so it raises no
second alarm.

The same pass drives a new PR head whose way to the gate ended before the gate started (GH-104): it reads the head and
starts the turn again, so such a task is not flagged. It leaves the head alone while a step (hygiene, scope,
widening) is in flight, a `head_retry` timer is armed, or the worker was sent back on that head for a broken PR rule.
See [PR head trigger](sched-gate.md#pr-head-trigger-gh-39-to-gh-43).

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
It refuses every backlog task, whatever its episode says: `resume` would queue parked work, which only a promote or
the milestone's start does.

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

At the end of each full reconcile pass the reaper starts a pass of its own, unless one still runs: it reads the open
resources of every project and tries no more than `ReapPerPass` (16) due removals per pass, across all projects:
first the ones never tried, panes and review worktrees
first, then the failed ones by id, starting after the last failed one tried, so failing rows rotate and never starve a
later due resource (SW-8). A resource is due when its task is `done` or `canceled`
(a `run_dir` only `RunDirRetain`, 7 days, after the task's last change), when its task is `failed` and it is a `pane` or `review_worktree` (a requeue keeps the branch and its tree), or
when it is a `pane` or `review_worktree` of an ended run that is not the task's latest. A due resource is removed
(`removeTree` over `worktree.Maker.Remove`, `RemoveDetached`, `DeleteBranch`; `RunFiles.RemoveRunDir`, `Runtime.Stop`) and released;
one that is already gone, or a pane of a run without a stored pane, counts as removed. A dirty worktree, or a branch
still checked out there, keeps `last_error` `dirty` and appends one `resource_kept` event when it turns dirty (SW-9).
Any other failure sets `last_error`, logs a warning and is tried again later (SW-8, SW-27). A store read error is
logged and skips what could not be read for that pass, without a `last_error`: that would end a salvage still owed
(SP-42). A resource whose task has no row gets one. The reconcile pass itself never fails on it.

On a worker host the same removals run over its runner; a due resource on a host that is not `up` takes no try and keeps
`last_error` `unreachable` ([remote hosts](remote-hosts.md#reaper-rh-26-rh-27)).

**Off the loop (SW-25, SW-26).** No command of the reaper runs on the loop, nor does the loop wait for a clone's git
lock on its behalf. The loop picks the due items, then handles them one by one: right before each removal it reads the
resource and its task again (`reapAgain`, `sweepAgain`), claims it (`reapClaim`) and runs the command in the background;
the posted answer is recorded and starts the next one. A resource released meanwhile, or whose task started again, is
skipped. While a claim is held, `launch` puts off a start of the same task, worktree or branch and runs it again once the
answer is recorded; a review waits for the claim of a review worktree of its project, because all reviews of one PR use
one path, and a review worktree is not due while a review of its task, or of one that replaced it directly or through others,
is in flight; replacements that cannot be read keep it too. A pane being closed
counts as closing (WD-23), and the pane of a task that still owes a salvage is left to that salvage (SP-42), as is a
directory of the sweep.

**Growing pause (SW-27, SW-28).** A failed removal waits `ReconcileEvery`, then twice as long after each further failure,
up to `ReapRetryMax` (1 h), counted from the start of the pass. The pause is kept in memory per resource, sweep directory
and wip branch, so a restart tries everything again. The failure is logged when it appears or changes, not on every try.
An owner's request for a pass ignores the pauses.

**Stop (SW-29).** Once fanind stops, no pass and no further removal starts; the drain waits for the one in flight and cuts
it at its deadline. The row of a cut removal stays open.

`Deps.Reap` (`*ReapTrigger`) lets `POST /api/v1/reap` ask for a pass: the loop sets `reconcileAt` to zero, so the
next step runs the full reconcile pass and with it the reaper (SW-16). `Remover` is the same removal for the merge
cleanup and the review's leftover guard (SW-12, SW-13); `Deps.Cleaner.Cleanup` takes the task id for it.

### Run temp directories (SW-22, SW-23)

After the resources, the reaper removes the [temp directory](worker-contract.md#the-runs-temp-directory) of each run
that has ended for good (`Deps.Temp`, `runtmp.Dirs`): its worker is marked closed, its task holds no review or verify
lease, and its task is `done`, `canceled` or `failed`, or the run ended and a newer run of the task replaced it. A paused run
therefore keeps its directory until its task ends or gets a new run. The directories are no rows of `resources`: the
loop remembers the ones it made, and the sweep finds the rest.

The sweep runs in the first pass after fanind's start and every `TempSweepEvery` (24 h). It lists the root of every
scheduled project's host and takes each run directory there: one of a run the store does not know goes, any other by the
rule above, never by age. Only a direct child of the root that is named like a run ID, is a directory and no symlink and
belongs to fanind's user is ever removed; anything else is logged once with its path and left alone. Nothing outside the
root is touched. A tree with read-only directories in it goes too.

Listing and removal run off the loop, one batch at a time, and none starts in a drain. A failed removal is logged with
the path and tried again by the next sweep; it changes no task. An unreadable root or store removes nothing.

A second fanind of the same user on one host must have its own `TMPDIR`: a run its store does not know is over for it.
The verify-fanin skill sets one, and the daemon tests keep no run directories unless they name a base.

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
successful stop, so no pane is closed twice. A worker on a host that is not `up` is closed once it is (RH-27). A failed close is retried at the next pass. The active run of a running
task is never touched.

## Reconfigure (CR-5 to CR-8, CR-11)

`Reconfigure(ctx, cfg)` posts the new config onto the loop and answers once the loop took or refused it, so the
scheduler's state is still touched by `Run`'s goroutine only. A `ctx` that ends before the loop takes the config
returns its error and changes nothing; so does a loop that takes no config within `Deps.ReloadWait` (default
`ReloadWait`, 30 s, on the injected clock), refused as `ErrLoopBusy` "scheduler busy, reload not applied" (CR-11); once the loop has it, the caller waits for the loop's answer, so the
reload and the scheduler never disagree about the config. A reload waits behind at most the posts before it, which the
loop takes `PostsPerTurn` per turn (CR-17). On the loop:

- when a project leaves, the stored events are applied first: posts of the same turn may have ended its tasks, and no
  later step reads the events of a project that is gone (CR-17).

- every project that leaves or enters must be idle: no task past `queued`, no slot taken and no picker in flight.
  One with a live task refuses the whole config as `ErrLiveTasks`, and nothing changes (CR-5, CR-8). A new
  `loop: fanin` project on a remote host is `ErrRemoteHost`.
- a project that leaves drops its cursor, error hold and stall state; its queued tasks stay queued in the store and
  are picked up again when the project returns. A project that enters gets its stored event cursor (or the newest
  event) and its CI holds armed, so the next step drives it.
- the config and the project list are swapped whole; the next step reads every limit from the new config. A lowered
  `max_parallel` or PR limit stops no worker and starts none until the live runs are below it (CR-6); a raised one
  spawns queued tasks on the next step (CR-7). Running runs keep the worker, model and timers they started with.
