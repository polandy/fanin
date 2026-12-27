# Scheduler: timers and nudges

The watchdog timers, owner dialogs and the nudge ladder (component `Timers`). Index and shared context: [sched](sched.md).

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
- **A timeout while the owner is asked (WD-40)**: a run that timed out, or passed `worker_max_wall`, while its task is
  in a state that cannot pause (`needs_owner`) is neither handed over nor gated, whatever runs remain, and the task
  does not move: in one transaction the run ends `timed_out` with the same detail and its timers are disarmed. The
  spares below still come first. The owner's open question stays answerable:
  - a question that needs no live worker (`stuck`, `blocker`, ...) stays as it is;
  - a question only the ended worker could take (`tool`, `scope`, `permission`, `dialog`, `transcript`) closes with
    `worker ended: ...` (AW-27) and is asked again in the same transaction as a `stuck` question with the same text,
    its options in the text and the same stop cause. Its options are `cancel` and `redirect`, recommended: the text of
    a redirect starts a fresh run with the owner's answer. The old option numbers no longer count,
    so a number without a question ID is refused ([owner](owner.md), `ErrStaleAnswer`). The owner gets a note for the new question (`notified` or `notify_failed`);
    its text ends with the answer command and the question's ID;
  - a replaced `scope` question can no longer widen by an answer. Its text names its paths in the command
    `fanin task scope <task> --add ...`, to run before the redirect, and leaves `Widen allowed_paths` out.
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
  A run whose remote host is not `up` is unknown without retries, and its run timers are only armed again, until the
  host is `up` ([remote hosts](remote-hosts.md#health-rh-28-to-rh-31), RH-31).
- **Stalled loop (WD-13)**: after each dispatch pass, a project that has a ready task, no
  busy slot (runs, pickers and planners count) and no event for that long is raised once: `ready task skipped` is
  logged per task with the dispatcher's reason (`model.Admit`'s `Admission.Reason`, a dispatch hold, else
  "no cause found"), and a `stalled` question (`AskNote`, no task moves) names the cause and a recommendation
  on the oldest ready task. The loop wakes at the due time. A paused or error-held project, or one whose host is not `up` (RH-31), is skipped. The open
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
- **Wall credit (WD-39, GH-65, WD-43)**: `wallCredit` (`internal/sched/drain_wall.go`) is the time a run's
  `worker_max_wall` leaves out. It covers the time the model quota held the run (`quotaWall`, in memory), the time
  fanind refused new verify runs and pushes with 503 `draining`, and the time the run waited for the owner's answer
  (`askedSpans`). Only the overlap with the run's own life counts, and
  time that both cover counts once. No other budget moves: `worker_timeout`, tokens, fix rounds and
  `max_runs_per_task` stay, and the `wall time spent` reason still names the whole running time.
  - The drain time comes from the event log, so it survives the restart. It starts at `verify_hold_started` (the
    verify hold) or at the `drain_started` of the full drain, whichever comes first, and ends at the next
    `drain_ended` of the process (`verify hold ended`, `process drain ended`, `process drain ended past drain_timeout`).
  - A cancel ends the credit at the cancel. A drain that a restart or a crash ended gets its `drain_ended` on the new
    process's first loop step, before any timer fires, so nothing after that start is credited.
  - A deploy drain credits nothing: it refuses no verify run and no push.
  - The limit moves while a drain is on, so the timer then looks again after `SlotRepoll` (30 s) at the earliest. A
    run whose limit falls within 30 s after such a look can end up to 30 s late.
  - An unreadable event log is an error of the timer, never a spent wall.
  - The answer time comes from the run's own questions in the store, so it survives the restart: each lasts from
    its `asked_at` until it is answered or closed, one still open until now, and several open questions until the
    last one is answered (overlaps count once). The kinds the run stops for count: `tool`, `scope`, `dialog`,
    `transcript` and `permission`; fanind's own unknown-status question (`tool` with cause `worker`) does not, nor
    does a question of an earlier run of the task.
  - A question the run worked through gives no credit: the run has a progress event (not a `stall spared` one)
    after the question and before its answer (until now while it is open): a `fanin_progress` note or a verify step,
    which a worker blocked in `fanin_ask` or on a dialog never sends. Heartbeats (`heartbeat`, `hook_progress`) never
    decide: a beat does not name its tool, and the worker that repeats its `fanin_ask` after a restart of fanind
    (the ask waits on the same open question) sends a hook beat while it still waits.
  - While a question of the run is open the limit moves with the clock, as in a drain: the timer looks again after
    `SlotRepoll` at the earliest and by the moved limit at the latest, then computes the limit again from the
    answer, so the answer needs no arm of its own and a run is neither ended early nor left without its timer.
  - A run already past its wall when it asks stays past it: the credit only moves the limit by the time asked.
    Such a run in `needs_owner` ends as WD-40 says. An unreadable question, progress or heartbeat read is an error
    of the timer, never a spent wall.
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
  | `queued_blocked` | queued, recorded wait `predecessor` (its first open `after` task not live), `active_pr` (no blocking PR live) or `parked_ceiling` | `state_since`, `queue_waiting`, `task_released`, `task_edited`, the `state_since` of that `after` task or PR, or what last released the wait | `queued_blocked`, 24h |
  | `owner_wait` | `needs_owner` or `paused`, cause of the newest `task_state` not `transient` | `state_since`, `question_answered` | `owner_reminder`, 24h |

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
  so `noteReading` arms the task's budget again after each write. The `ci_backlog` note words the phase as a
  runner backlog and recommends waiting (the run is queued, not stuck; a re-run only adds to the queue), else adding
  runners or cancelling other queued runs.

  A gating task whose current verdict is green and ready (the go wait) or that holds a merge, pre-go, verify or
  review lease has no budget: its age is `fanin_task_state_age_seconds` (fanin-536) only. Every other state has
  none either.

  A queued task whose first `after` task that is not done is live (queued, running, gating, post_merge,
  needs_owner or paused) waits as planned and has no budget: that task carries its own budget or owner question,
  so a chain of waiters behind a running task asks nothing, and a chain whose head stalls asks once, for the head
  (fanin-1008). An `after` task that is backlog, failed, canceled or unknown drives nothing: the first waiter behind
  it is the head of the stuck chain and its `queued_blocked` counts from that task's `state_since`; the waiters
  behind the head wait on a queued task and ask nothing. Every `after` id stands for the end of its `superseded_by`
  chain (`Store.ResolveAfter`, CH-17), so a failed task whose replacement is live is live.

  A wait of kind `active_pr` is judged by the PRs that block this waiter (`activeHolder`,
  `internal/sched/state_budget_chain.go`; `model.Blocking`, the admission rule of CH-8, CH-60 and CH-64): the PRs of
  its lane under `lanes`, the overlapping ones under `disjoint` (all when the slots are full), every holder in a plain
  serial or `optimistic` project, else the active PRs at the limit. One live blocker makes the wait live: a PR that is not parked
  whose task is queued, running or gating; a queued holder carries its own budget. A `post_merge` task holds no PR.
  Otherwise the first blocker by task id is the stuck end, a parked one included, and the waiter's clock counts from
  its `state_since`; every waiter behind it has its own budget. `parked_ceiling` always runs the clock, since its
  holders wait on the owner.

  Without a blocker the clock runs, from the newest moment another task of the project may have stopped blocking: the
  `state_since` of one that is `post_merge`, `failed`, `done`, `canceled`, `needs_owner` or `paused` (with or without an
  open PR: a serial holder without one is dropped once its run ended) or whose PR is otherwise parked (held, or queued
  on its reserved numbers, CH-76), of a started task (one with a run) that is `queued` again or put back to `backlog`,
  with or without a PR (a task that never ran does not count), or the creation of an active hold. It does not ask which
  of them blocked, so the rule holds under every `serial_parallel` mode and the active limit. For a `predecessor` wait
  whose `after` tasks are all done it is the newest `state_since` of those. So a waiter that was silent for long is not
  noted the moment its blocker merges or parks, and it is noted a full budget later when it still waits.

  A chain that cannot be read, and a cycle or an over-long chain of `superseded_by` links, is an error of the pass,
  never "live" and never a note. A cycle or over-long chain fails the pass only after every other task's budget
  is armed and the other due timers fired; a failed store read fails it at once.

  A `task_state`, `task_superseded`, `hold_set` or `hold_lifted` event therefore also arms the budget of every queued
  task, of any project, that waits on the task, directly or through `superseded_by`, and of every task of its project
  whose wait is `active_pr`; when these waiters cannot be read, the next timer pass arms every open task. The timer is
  armed after the event handlers of `task_created`, `task_state`, `result_reported`, `gate_verdict`, `gate_retried`,
  the review ends, `queue_waiting`, `task_released`, `task_edited`, `question_answered`, `owner_go`, `task_resumed`,
  `task_superseded`, `hold_set` and `hold_lifted`, and at start for every open task; a timer already due at the same
  time stays, so a restart keeps each deadline. `reconciled` never arms it. A phase change without an event (a gate
  wait armed after a pending read) is found when the timer fires: the loop decides the phase again and, not yet due,
  arms the new end. Past it, in one transaction, it disarms the timer, appends `budget_exceeded` (`phase`, `budget_s`,
  `since`) and sends one note (`notified`): the task, the phase, its age, the budget, the one thing it waits for and the
  phase's recommended command. It asks no question and moves no task; the counter
  `fanin_state_budget_exceeded_total{phase}` counts it. A `reported` budget whose run's agent is still seen at work
  records and notes nothing: its timer is armed for one more budget (WD-37). A `queued_blocked` note names the stuck
  end of the chain and what it waits for (`It waits on x0, which is failed.`; `unknown` for a task the store does not
  know), a `parked_ceiling` one a free place among the open pull requests (UT-19). No phase recommends a resume: none changed the task's input. A
  `budget_exceeded` of the same phase and `since`
  keeps the budget off, so neither a later firing nor a restart notes it again; a `queued_blocked` one keeps it off for
  the whole queued stay, so a new wait kind (`queue_waiting`) sends no second note; only a new `state_since`,
  `task_released` or `task_edited` starts a new stay. An open `budget` question of an older version is closed at start,
  once, as `superseded by the note`, without a new note (WD-42). An
  arm that cannot read the store is logged and owed: the applied event stands and the next timer pass arms it; failing
  there holds the project like a store fault.

## A timer whose handler fails (WD-41)

A failed handler of one task's timer concerns that task only. `fireTimers` goes on with the next due timer, and the same
step fills the free slots. `putOff` (`internal/sched/timer_fire.go`) writes, in one transaction:

- **The next try.** The timer keeps its id and is armed again `RetryAfter` (30 s) later. Each further failure doubles
  the wait, up to `TimerRetryMax` (30 min). The wait is read from the timer's row (due time less arming time), so a
  restart keeps it. A same-kind timer that the handler armed before it failed is replaced.
- **One event.** The first failure appends `timer_failed` (attrs `timer`, the kind, and `timer_id`) with the error as
  its detail. A later failure of the same timer id appends none and is only logged (`sched: timer failed, tried again
  later`).

The failure ends when that timer id is no longer armed: the handler succeeded (it disarms the timer or arms a new one
with a new id), or something else disarmed it. A later failure is a new one: a new event and a wait of 30 s.
`fanin why` adds the timer, its error and the next try to the sentence of whatever holds the task, while the timer is
armed.

Still held as a project (FP-12) for `RetryAfter`:

- a store fault (`store.IsFault`: the database refused or lost a statement, or a stored value is unreadable), and a
  failure that cannot be recorded. A violated constraint (a unique or foreign key) is the handler's own error, not a
  fault; a trigger that refuses a write is a fault;
- a drain that refuses the handler's work, which is no failure;
- a timer without a task (`base_watch` and the like), which has no task to name it on.

## Held budgets (WD-34 to WD-36, DP-25)

While something other than the task keeps it from its next step, its budget does not count
(`internal/sched/budget_hold.go`). The timer looks again every `SlotRepoll` (30 s), writes no `budget_exceeded` and
notes nothing; `fanin_state_budget_held_total{cause}` counts each such look.

| Cause | Held phases | Ends |
|---|---|---|
| `drain`, the process drain | `reported`, `review_start`, `ci_pending` on a red verdict, `queued_blocked`; `gate_read` in a stop only | the drain ends, or `drain_timeout` after its start |
| `drain`, the deploy drain | `queued_blocked` | its deadline (DP-18) |
| `verify`, a verify or push of the latest run in flight | `reported` | the call ends, or `push_verify_timeout` (45 min unset) after the report |
| `slot`, a fix round waiting for a worker slot (CH-10) | `ci_pending` on a red verdict | the return gets a slot or the verdict is no longer red |

Past its deadline a drain holds nothing and each budget counts as before, so a drain never hides a stuck task for
longer. A process drain has no stored deadline; `drain_timeout` from its start is its deadline here.

After a hold the budget starts anew. A verify or slot hold moves the start to the last look that found it. A process
drain that ended inside its deadline, by `fanin drain --cancel` or a restart, appends `drain_ended` (`process drain
ended`; past the deadline `process drain ended past drain_timeout`, which moves nothing). The end of a verify hold
that was canceled or cut by a restart (`verify hold ended`, WD-39) moves nothing either. `reported`, `gate_read`,
`review_start` and a red `ci_pending` count from that event. `queued_blocked` does not: what blocks it is not the
drain, and restarting a 24 h budget on every deploy would hide it.

While a drain holds worker starts, no `stalled` question and no `fix_blocked` is raised: no worker may start then.

`fanin why` names each wait with an existing reason code, so the API's `reason_code` values stay as they are: `hold`
for the deploy, `lease` for the verify, `no_slot` for the slot wait with the tasks that hold the slots.

## Owner dialogs (AW-9, WA-3, OA-1 to OA-3)

`Deps.Owner` is the owner channel (`sched.Questions`; fanind passes its `*owner.Service`). Without it a dialog is
only watched, and the timeout spares it.

- **Dialog (AW-9).** A runtime `dialog` event with options becomes `Owner.AskDialog`: an owner question of kind
  `dialog` on the run, the task in `needs_owner`, and one note. The same dialog again (a re-read, a restart) asks
  nothing new. A dialog without options or one the question model refuses is asked with its screen text and presses
  no key (AW-70). A `Repeat` is asked only when the task has no open question and no answer of the run came after the
  look (AW-71).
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
