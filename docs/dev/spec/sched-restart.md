# Scheduler: restart and limits

Restart at any time, drain, activity leases and the limits of the scheduler (component `Reconciler`). Index and shared context: [sched](sched.md).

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

A store read that ends in `store.ErrNotFound` while `resumeLoop` resumes one task stops only that task (`stopResumed`,
BR-20): it is paused with `not resumed after the restart: <error>`, its run ends canceled and the owner gets the stuck
question. A `post_merge` task goes to `needs_owner` instead, as it cannot be paused, and a task that already waits on
the owner stays. Every other task and project starts. Any other store error, and a task without a run to end, stops the
scheduler.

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

### Drain (RP-16 to RP-20, RP-41 to RP-43, RP-53 to RP-62)

`Deps.Drain` is the drain switch fanind's API and scheduler share (`internal/drain`); nil never drains.
`drain.Start` (`POST /api/v1/drain`, `fanin drain`) drains without stopping; `drain.Stop` (fanind's stop signal)
drains and then ends `Run`.

A drain that is not a stop has two stages (`drain.Stage`), so that work a restart cuts goes on while long verify runs
end:

- **Verify hold** (`verify_hold`): `Start` enters it while a verify run is in flight. `BeginVerify` answers
  `drain.ErrDraining`, so no new `fanin_verify`, push or push guard tier starts. `On()` stays false: the scheduler
  refuses nothing, and leases, reviews, fanind's own verify runs, picks, PR hygiene, spawns and gate rounds go on
  (RP-53). Without a verify run in flight `Start` is the full drain at once (RP-55).
- **Full drain** (`draining`): when the last verify run ends, the same lock turns the hold into the full drain, so no
  verify run slips in between; the rest of this section is about it (RP-54).
- **Hold limit** (RP-59): the hold lasts at most `self_deploy.verify_hold_max` (`Config.VerifyHoldMax`, default 5m,
  also without `self_deploy`), from the `Start` that entered it on the injected clock. fanind's `verify-hold` loop
  (`drain.WatchHold`) then calls `CutHold`: it closes the hold's cut channel (`drain.Cut`, read by each tier right
  after `BeginVerify`) and turns the hold into the full drain under the same lock. `verify.Service` cancels the
  running step's context on the cut, so the runtime kills its process, ends a heavy step's wait for the host lease,
  starts no further step and answers `drain.ErrInterrupted` (an `ErrDraining`) without an outcome note: the cut run
  is no verdict, no verify failure and no fix round. A cancel inside the hold keeps the runs and replaces a closed cut
  channel, so a later verify is not cut at once. The push guard's tier is cut the same way; its `git push` is denied
  with the drain text and is no repeat.
- The loop wakes on `Changed()` and records the start of the hold as one `verify_hold_started` daemon event; a cancel or
  a restart out of the hold as `drain_ended` (`verify hold ended`). They bound the
  [wall credit](sched-timers.md) of the live runs (WD-39).
- `Stop` goes to the full drain at once, also from the hold. `Cancel` ends either stage (RP-57).
- `Draining()` is true in either stage and `Status()` gives the stage with the runs it waits for; self-deploy and the
  API read these. The scheduler and the routes that start work read `On()`.
- `verify.Service` counts each tier through `verify.Deps.InFlight`, from before its first step until the last step's
  process ended, also when the caller hung up. The verify route and the push guard are both counted there; the push
  route counts the push itself too (RP-56).
- fanind logs `drain: holding new verify runs` with the count, then `drain: verify runs ended, draining`, or
  `drain: verify hold reached verify_hold_max; ...` with the runs it stopped.

#### Repeat after the restart (RP-60 to RP-63)

A `fanin_verify` or `fanin_push` that the hold or the full drain refuses, or whose tier the limit cut, is stored as a
repeat (`internal/drain/repeat`, table `drain_repeats`: run, kind `verify` or `push`, the worktree's head read through
`verify.Service.Head`, the push's branch, title and body). The route answers 503 `draining` with a text that names the
head and says that fanind runs the call again by itself once after the restart (or once the drain is canceled) and
sends the result to the pane, so
the worker neither retries in a loop nor reports blocked. A head that cannot be read stores nothing and the 503 keeps
the plain drain text. A second refusal of the same kind replaces the row.

- At the start, and each time a drain is canceled (`fanin drain --cancel`, also the one `deploy-self.sh` runs after a
  failed deploy; it wakes on `Changed()`), fanind's `repeat` loop (`Repeater.Watch`) runs each stored row side by
  side, unless fanind drains (RP-63). A row stored when no drain is on any more (the drain was canceled between the
  refusal and the store) wakes the loop too, so it never waits for a later cancel or restart. It marks the row
  started first; a row that was already started (a crash cut its repeat) is not run again, and the worker is told to
  call the tool again. A run or task that ended drops the row with no message. A head that moved drops it with no
  message. A head that cannot be read is no verdict: the row goes and the worker is told, with the error, to call the
  tool again. Otherwise the call runs with the run's own token: a verify through the same service as the route, a
  push through the same `sched.Pusher`, so a push never skips its verify. A repeated push counts as in flight in the
  drain (`BeginVerify`) until it returns, as on the push route, so a drain started during its delivery holds instead
  of restarting fanind. If fanind drains again, the row is kept unstarted for the next replay. The row is deleted
  even when fanind stops during the call, so a finished repeat is never left marked started. A replay deletes or
  unstarts only the row it started (`DropStartedRepeat`, `UnstartRepeat`): a newer call of the same kind that a new
  drain stored meanwhile clears the start and stays for the next replay.
- The result, a refusal or an error reaches the worker as a prompt in its pane (`WorkerRuntime.Prompt`), unless the
  run ended meanwhile; then the row goes. A worker that makes the call again itself and gets an answer takes the
  repeat over: the route drops the row of that kind, also when the answer is a refusal (403 or 502 of a push, 409 of a
  verify).
- While a repeat of the run is stored, a `blocked` report with reason `env_broken` or `verify_red_outside_diff` is
  refused (`report.ErrRepeatPending`, 409) and records nothing; `needs_secret` and `needs_decision` pass (RP-61).
- The rows live in the store, so a crash of the restart keeps them; ending the run (and so ending its task) deletes
  them (RP-62).

The full drain:

- `drain.Cancel` (`POST /api/v1/drain/cancel`, `fanin drain --cancel`; DP-13) ends a drain that `Start` began and
  answers `drain.ErrStopping` after a `Stop`. The loop reads `Started()` afresh while not draining and wakes on
  `Changed()`, so held work starts at once and a later drain records `drain_started` again.
- On the first full drain of either the loop records one `drain_started` daemon event (no project, no task).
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

## Limits

- `loop: fanin` on a remote host needs the host's worker keys: the config validator refuses it without them
  (`config.ErrInvalid`, rule `remote-host-keys`, CR-16) at validate, start and reload. A host wired only after the start
  (`Deps.RemoteHosts`), such as one a reload adds, is `ErrRemoteHost`: restart `fanind`.
- Picker reservations and the stopped state after a consumed pause are held in memory. A restart re-derives them
  from the store: a queued task picks again, and a project with an unconsumed pause consumes it again.
- An activity that ignores its ctx past its lease keeps running until it returns; its result is dropped.
- A restart loses at most the head read, delivery, gate turn, pre-go check or review in flight; each is read or run
  again. The CI fix nudges of a stop between the merge record and the nudges, and the owner note of a hook that
  failed just before the stop are not resumed.
- A plain idle status (no background footer) re-emitted on re-observe right after a `continue` nudge climbs to the
  next ladder step one FooterWait early; the footer wait itself is restart-safe (RP-2).
