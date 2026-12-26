# Scheduler: loop state and phases

The loop state the scheduler persists, the decision facts and the resume by task phase. Index and shared context: [sched](sched.md).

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
- under `merge.policy: go`, the head that may merge (`ready_head`), the head the owner is asked about (`asked_head`)
  and the head the go was for (`go_head`).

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
| `gate_phase` | fact | `reading` (a gate read, or a step before the go's question off the loop, MG-43) or `checking` gives `gate_wait_ci`, `waiting_go` or `gate_ready`, phases a stored gate wait or a standing go give too, and the resume of each differs by it (a first read or a read now) |
| `go_stands` | fact | gives `gate_ready` with a ready or asked head and `gate_wait_ci` without, both also given by other inputs; the loop's `goAgain` restores from it |
| `gate_state` | fact | the gate's waits, read errors and polls (JSON) |
| `review_head`, `ready_head`, `asked_head`, `go_head`, `gated_head`, `review_fail_head`, `review_fails`, `repairs` | fact | heads and counters |

No map field of `Scheduler` mirrors the phase: the phase is written from them at each flush, so a phase lookup would
read a value one flush old within the step and a store read per check. Each one is one of:

- the in-process source of a loop column or the phase: `held`, `goAgain`, `busy`, `gates`, `readyHead`, `askedHead`, `goHead`,
  `reviewed`, `reviewFails`, `repairs`, `inflight`, `asides` (and `heads.gated`, the retries, outside the struct);
- a fact the phase does not hold, a head, count, outage or marker of work this process runs off the loop: `errHold`,
  `watched`, `spawning`, `closing`, `saving`, `salvaging`, `picking`, `headReads`, `netDown`, `hygieneDown`, `treeWaits`,
  `filesReads`, `slotWaits`, `drainHeld`, `mergeErr`, `prReading`, `stuckReads`, `policyRefused`, `syncs`, `scopeChecked`,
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
| whether that go was given on the ready verdict of its head, recorded since the task last left `gating` (`go_covers`, `left_gating_seq`) | `owner_go`, the verdict before it and `task_state` | `goCovers`: only such a go covers owner findings (MG-51); `goShort`: any other ends once a verdict follows it or the head differs (MG-52), or its re-gate finds an owner finding (MG-54) |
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
