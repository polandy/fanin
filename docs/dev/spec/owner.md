# Owner channel

Status: implemented in `internal/owner` (service), `internal/api/owner_routes.go` and `internal/api/wait.go`
(routes), `internal/api/client/owner.go` (client) and `cmd/fanin/cmd_{answer,go,hold,pause,wait}.go` (CLI).
Direction: [concept](../concept.md), C-LOOP, migration step 4.

## Questions

- A question is an `owner_questions` row ([store](store.md)): the task moves to `needs_owner` in the same
  transaction, and `question_asked` is logged. `owner.Service.Ask` takes a `model.OwnerQuestion`;
  `AskDialog` turns a worker's dialog (text and its numbered options, up to `model.MaxDialogOptions` = 9) into one
  (SCENARIOS AW-9). A task already in `needs_owner` keeps its state.
- `AskDialog` asks once per dialog: an open question of the run with the same text and options is returned as is,
  with no new note. Any other open question of the run is answered `superseded by a newer dialog`
  (`owner.SupersededAnswer`) in the same transition as the new one.
- A dialog without options becomes a pane question (`OwnerQuestion.PaneOnly`): the screen text with `Answered in the
  pane` and `Look at the pane again`, whose answers reach no worker (SCENARIOS AW-70). The option marked
  `(Recommended)` is the recommended one (OA-105). `AskDialog` waits for an answer that is being delivered.
- `AnsweredInPane(run)` answers every open question of the run with `answered in the pane`
  (`owner.AnsweredInPaneAnswer`, logged `owner answer for <run>: answered in the pane`) and moves the task back to
  `running`; nothing is delivered (SCENARIOS WA-3). A run without an open question changes nothing.
- `AskRun` asks a run's `tool` question (a worker's `fanin_ask`, [worker contract](worker-contract.md#ask)) once
  the same way: the same open question is returned, another open `tool` question of the run is answered
  `superseded by a newer question` (`owner.SupersededQuestionAnswer`). `WaitAnswer(id)` blocks on
  `store.Changed` until the question is closed and returns it; a canceled context leaves it open (SCENARIOS AW-24).
- Kinds: `tool` (a worker's `fanin_ask`; an option number, or free text when `allow_text` is set; the answer goes
  back as the tool result, nothing is typed) and `dialog` (a worker's numbered menu; only an option number is a
  valid answer) and `transcript` (a question in the worker's output; free text too when `allow_text` is set) and
  `plan` (a plan revision to approve, drop or answer with feedback; nothing is delivered, the scheduler reads the
  recorded answer, see [plan](plan.md)) and `stuck` (a task that stopped without a result, asked by `AskStuck` with no run and no state change; its
  answer runs an owner command, see below) and `mockup` (a green mockup PR to approve; `approve` and `reject` run `gate_retried` and cancel in the answer's transaction, `request changes` takes `--text` and prompts the run's worker with it, SCENARIOS MG-13).
- `AskWith(ctx, q, before)` is `Ask` that first runs `before` in the same transaction, so a caller's own write (the
  plan revision) and the question land together or not at all (SCENARIOS PL-3).

`Service.SetNotifier` sets the push channel ([notify](notify.md)) through the port `owner.Notifier`
(`NotifyQuestion(ctx, project, id, question)`); `cmd/fanind` wires `notify.Questions`, so `owner` imports no edge
(SCENARIOS QL-35). After the question is stored, `Ask` sends one
note and logs `notified` or `notify_failed` with the project; a failed send never undoes the question
(SCENARIOS OA-7).

A state budget that runs out asks nothing: it sends a note ([sched-timers](sched-timers.md), WD-42). The parked
question of a fix-lane task is asked only while the task has no other open question, of any kind, and names what the
task waits for: the ci hold, the predecessor, its PR, else the owner (CH-115).

## Answers

An answer to a `stuck` question delivers nothing: after the parse it runs the picked option's command with the
reason `owner answered question <id>`: `resume` is `ResumeTask`, `release` is `ReleaseTask`, `release dependents`
releases every queued task that waits on this one, `cancel` is `Cancel`, `lift ci hold` lifts the `ci`
hold the cancelled task was to fix and `keep ci hold` only closes the question. On a `needs_owner` task, `retry gate`
moves it back to `running` and logs `gate_retried` with its latest run; the task must have a PR, its own `PR` or the
one its latest run reported as `done_pr`, and the question offers `retry gate` on exactly that test; `mark
done` ends it `done` and its open run `canceled` with `marked done by the owner` and logs `task_marked_done`
(`RunID`: the run it ended). Either is `ErrNotWaiting` on a task that is not `needs_owner`, and `retry gate` also on
a task with no PR (SCENARIOS OA-17). The command closes the question; a refused command is the
answer's error and the question stays open (SCENARIOS OA-15).

The owner's plain `resume` of a task whose latest run reported `blocked` also stores `owner.ResumeWithoutNote` as an
`owner_note` in the same transaction, so the next run takes the option it recommended and does not ask again
([gate](gate.md), the owner's note for the next run). `ResumeTask` without a note does the same. A `--note` or typed
text replaces the sentence, and fanind's own answer, a plan task and every other option store none (SCENARIOS OA-104).
The `resume` option of a plan task does not promise a note (`owner.DescResumePlan`), since its planner takes none.

The steps below are for every other kind than `stuck`.

`Service.Answer(ctx, task, raw, ref)` takes the task's only open question; with several open questions and no `Ref.QuestionID` it is `ErrAmbiguousAnswer` (409 `conflict`) listing each ID, kind and options and naming `--question` (SCENARIOS OA-53).
A `stuck` question asked in the step that ended its run, in place of a question of that run (closed `worker ended: ...` at
the same time, WD-40), takes an answer without `Ref.QuestionID` only with text, which redirects. Anything else may have
been read from the old question and is `ErrStaleAnswer` naming the new ID and options; `Ref.Revision` alone does not
bind it, as the new question leaves the revision as it was. `ask` moves the task to
`needs_owner` before it stores the question, so `TaskRevision` is the revision an answer must name.
`owner.Ref` (`QuestionID`, `Revision`) binds the answer: a set field that names an unknown or closed question, a
question of another task, or a revision other than the task's current one is
`owner.ErrStaleAnswer`, and nothing is sent or recorded (SCENARIOS OA-9). Empty fields are not checked.
A named open question is answered whichever it is, and answering one never closes another; the task stays
`needs_owner` until its last open question is closed (SCENARIOS OA-53).

1. Parse: a single digit 1–9 that names an option picks it; free text only when the question allows it. Anything
   else is `owner.ErrInvalidAnswer` with the options listed (`1) ship, 2) wait`); nothing is sent or recorded
   (SCENARIOS OA-1).
   A dialog option the worker shows as `Type something.`, `Type something else` or `Chat about this` is a free-text option
   (`Option.FreeText`, `model.FreeTextLabels`). `Answer` with `--text` (`AnswerRequest.Text`, `fanin_answer` `text`)
   picks it (the number in the answer, else the first one) and types the text: a key press, then the text typed
   into the dialog's text field and submitted (`WorkerRuntime.Type`, never a prompt: the worker is still blocked
   in the dialog); the answer is recorded as `<label>: <text>`. Text on a question without such an option, on a plain
   option, or a free-text option without text is `ErrInvalidAnswer` and sends nothing (SCENARIOS OA-21). If the text fails after the key went in, the delivery fails and records nothing; the pane then shows the open text field, so type the text there.
2. Deliver through the `owner.Deliverer`: a key press for a dialog, a prompt for a transcript answer. A failed
   delivery is `owner.ErrDelivery` and records nothing (SCENARIOS OA-3).
3. Record: in one transition the question is answered and marked as the owner's (`AnsweredBy` `owner`; a pane answer is `pane`,
   fanin's own closes `fanin`; `question_answered` with `owner answer for <run>: <answer>`, SCENARIOS OA-2) and the task leaves `needs_owner`: to `running` when the question names a run, else `queued`.
   The task write expects the revision read before delivery: a task another writer moved on meanwhile is left as
   that writer left it, and only the question closes (SCENARIOS OA-10).

Answers and pane answers are serialised, so one question is never delivered twice. `Service.SetDeliverer` sets the
deliverer: with a `loop: fanin` project fanind sets the scheduler's `sched.OwnerDelivery` (key press or prompt into
the run's pane, [sched](sched.md)); without one it keeps `owner.NoDeliverer`, and answers fail closed.

## Commands

| Call | Effect |
|---|---|
| `Go(task)` | the task must be in `gating`, else `ErrNotReady`; logs `owner_go` (SCENARIOS OA-6). The `Go` answer to a `gated` question does the same bound to the question's head, refused with `ErrHeadMoved` once that head moved (MG-34) and with `ErrConfirmSession` for a head that needs the confirm session (OA-107). The API no longer calls it on the owner token: it runs when an `Approve` applies a go ([Confirmation](#confirmation-of-go-and-cancel)) |
| `RequestGo(task, ask)`, `RequestCancel(task, replacement, reason, cascade, ask)` | check the go or cancel as `Go` or `CancelWith` would (the same `ErrNotReady`, `ErrNotCancellable`, `ErrBadReplacement`, `store.ErrNotFound`) and store a pending confirmation; the task does not change (OA-68) |
| `Approve(id, by)`, `Deny(id)`, `Confirmations(status)` | see [Confirmation](#confirmation-of-go-and-cancel) |
| `Cancel(task, reason)` | ends an open task `canceled`: its open run is `canceled`, its open questions are answered with the cancel, and `task_cancelled` with the reason (default `DefaultCancelReason`) is logged last. A `done`, `post_merge` or `canceled` task is `ErrNotCancellable`. The scheduler then closes the worker's pane, frees a merge lock the task left and drops a go still waiting for the lock (SCENARIOS OA-8). A replacement also becomes the task's `superseded_by` through `SupersedeTx`; a title never names one, so without it each dependent drops its wait on the canceled task, with a decision record and `task_released` (actor `fanind`: `fanin dropped the wait for <id>: it was cancelled without a replacement`), and is asked nothing (OA-22, OA-47, OA-49). The dependents are the queued tasks of any project whose wait ends in the task (`Tx.OpenWaits`, XP-40 to XP-43); one that cannot be read fails the cancel (XP-48). A replacement is of the task's own project and closes no circle over all projects; a moved wait keeps its level (XP-42, XP-45, XP-46). `CancelCascade` / `CancelWith(..., cascade)` also cancels the queued dependents recursively with the same reason; a cascade with a replacement is `ErrBadReplacement`. `CancelEffects(task, replacement, cascade)` gives the effect line for the owner's approval and changes nothing: `3 tasks no longer wait for it and can start: quill-4 (quill), harbor-7 (harbor), fanin-13`, `Cancelled together with the 3 tasks that wait for it: ...` (the whole cascade) or `3 tasks wait for <replacement> instead: ...`; a task of another project carries its project, and no waiter gives no line. No confirmation carries the line yet (UT-16) |
| `Supersede(old, by, reason)` | sets `old.superseded_by` to `by` and logs `task_superseded` (`<old> superseded by <by>[: <reason>]`, with the actor), then logs `task_edited` on each queued task of any project whose wait moved (actor `fanind`: `fanin moved the wait from <old> to <by>: <old> was replaced`; a cancel with a replacement logs it too) and closes the open stuck questions of the queued tasks that are no longer stranded, in `old`'s project and in every project of such a waiter (XP-44, XP-47). `old` must be failed or canceled, `by` another, not canceled task of its project, and neither the chain nor the waits of all projects, backlog included, may cycle (XP-46, XP-46a; a circle that only lies behind `by` was there before and refuses nothing, XP-46c); else `ErrBadReplacement` naming the rule, and nothing changes. `SupersedeTx` is the same inside a transaction, shared by cancel and intake (`--replaces`). While `by` is open it also inherits through `Tx.InheritFix` what made `old` a fix: the fix lane at `old`'s place (the earlier `fix_lane_seq`) with its fix cause, the `fix_task` of the suspect tests and active ci holds, the lane duplicates, and `old`'s priority when it ranks higher (OA-63). When `old` has a `task_expedited` event and `by` got the fix lane, `by` gets one too (`<original detail> from <old>`, attr `inherited_from`; `start_now` and its suffix are not carried, and an inherited detail names only the direct predecessor; no owner touch or steering), and the `task_superseded` detail gains `; <by> inherited the expedite of <old>` before the rank note (OA-103). A queued or paused `by` also takes `old`'s rank (`Tx.SetTaskRank`), so tasks ranked behind `old` stay behind `by`; the `task_superseded` detail ends with `; inherited rank <n>`, or with a note that `old` has no rank (rank 0) and `by` keeps its append place (OA-67). Stuck checks and release resolve each wait through the chain (OA-48, CH-17) |
| `ResumeTask(task, reason)` | queues a `paused`, `needs_owner` or `failed` task again: its open run ends `canceled` and its open questions are answered with the resume, and `task_resumed` with `resumed by the owner: <reason>` (`RunID`: the run it ended, if any) is logged last. Any other state is `ErrNotResumable` (SCENARIOS OA-11) |
| `ReleaseTask(task, drop, reason)` | drops (all, or only `drop` when set) a queued task's `after` waits on `failed` or `canceled` tasks and logs `task_released` with `released by the owner: dropped <ids>: <reason>`. A task that is not queued or has no such wait is `ErrNotStranded` (SCENARIOS OA-12) |
| `SetPriority(task, priority)` | sets the priority of a queued task and logs `task_prioritized` with `priority set by the owner: <old> -> <new>`. A priority other than `high`, `normal` or `low` is `ErrInvalidPriority` (the Queue view offers `high` and `normal` only), a task that is not queued `ErrNotQueued` (SCENARIOS OA-20) |
| `WidenScope(task, globs, reason)` | adds the globs to the task's `allowed_paths` (deduplicated, over the cap compacted by `scope.Merge` with the project's `quality.guard_paths` from `SetGuardPaths`, then `scope.Validate`) and logs `scope_widened` with the added entries and the reason; every open `scope` question of the task whose `WidenPaths` the new list covers is answered `Widen allowed_paths` by `fanin` and its task resumes (SC-10, SC-12). No globs is `ErrNoGlobs`, an invalid glob `scope.ErrInvalid`, a finished task `ErrScopeClosed`. A `scope` question ([model](model.md)) answered with `model.ScopeWiden` does the same with its `WidenPaths` in the answer's transaction (SCENARIOS SC-3) |
| Owner workarounds | `AddCIHold`, `LiftHold`, `SetCIHoldFix`, `ResumeTask`, `Cancel` with a replacement, `WidenScope` and `Expedite` each append one `owner_intervened` event in their transaction, with the kind key (`model.InterventionHoldAdd`, `InterventionHoldLift`, `InterventionHoldFix`, `InterventionTaskResume`, `InterventionTaskCancelReplace`, `InterventionTaskScopeAdd`, `InterventionTaskExpedite`) in the `kind` attr and the task (the hold's fix task for a hold). `store.AnswerQuestion` appends `InterventionAnswerOffRecommendation` for an owner answer that is not the recommended option's label; an answer by fanin or the pane, an auto answer, a refused command and a cancel without replacement log none. The stats measure `owner_interventions` counts them (SCENARIOS OA-52) |
| `Expedite(task, reason)` | puts a queued or paused task in the fix lane for good (`OwnerTask` too when it has its own prompt), queues a paused one again and logs `task_expedited` with `expedited by the owner: <reason>`. A full lane queues the task in lane order, never refuses it (CH-21); any other state than queued or paused `ErrNotExpeditable`, an empty reason `ErrReasonRequired` (SCENARIOS OA-32) |
| `ExpediteMatched(task, reason, model.ExpediteOpts{Force, Now})` | `Expedite` that answers with the open lane task the task duplicates (same cause key, shared test name or shared file; never a check name alone): then the task stays queued behind it (`duplicate_of`, `fix_duplicate`, a paused task is queued again), no start now is set and the match is returned. `Force` enters the lane anyway (SCENARIOS CH-39). A task already in the lane skips the match and keeps its lane place. `Now` also sets `tasks.start_now` (`Tx.SetTaskStartNow`): the task starts at the next dispatch pass ahead of every queued task (sched CH-63); `task_expedited` then has the detail `expedited by the owner: <reason> (start now)` (`model.ExpediteNowSuffix`) and the attr `start_now=true`, and the expedite is one `owner_intervened` (`task_expedite`) as any other (SCENARIOS OA-95) |
| `AskStuck(task)` | stores the `stuck` question of a stuck task without changing its state and pushes a note: `resume` (a plain one tells the next run of a task whose latest run reported `blocked` to take its recommendation, [Answers](#answers)), `release dependents` (only when queued tasks of any project wait on the failed task; its count, the count of the tasks a `cancel` leaves stuck and the release itself cover every project, XP-49) and `cancel` for a paused or failed task; `retry gate`, `resume`, `mark done` and `cancel` for a `needs_owner` task whose latest run reported `done_pr`, else `resume`, `mark done` and `cancel`; `release` and `cancel` for a queued task behind a failed one (a canceled one is released at once, OA-22); `keep ci hold` and `lift ci hold` for a canceled task that is still the fix task of an active `ci` hold (MG-8). `lift ci hold`, `requeue fix` (free text: the hint) and `keep ci hold` for a `needs_owner` fix task of an active `ci` hold whose latest run reported `nothing` (MG-17); fanin does not auto-answer it. The first option is recommended; a `needs_owner` question whose `task_state` carries the `resume` attr (a repeated red of the task's own tests, GH-53) recommends `resume`. A task with an open question, or one that is not stuck, gets none; it returns whether it asked (SCENARIOS OA-13, OA-14, OA-16) |
| `QueueBatch(project, batch)` | applies `batch.Ops` (a priority change via `SetPriority`'s rules, a move via `MoveTask`'s, or both, priority first) in one store transaction: one error rolls every op back. A `batch.Revision` above 0 that is not `store.QueueRevision(project)` is `ErrQueueChanged` (409 `stale`). No ops, more than `model.MaxQueueBatchOps` or an op with neither priority nor place is `ErrInvalidBatch`, a task of another project `ErrCrossProject`. The answer is the queue revision the batch left and the undo: the old priorities, then each moved task `after` its old predecessor (or `top`), in the old order, which rebuilds the old order exactly while the revision holds. A scheduler start waits for the batch's commit (one write connection), so it never lands mid-batch (SCENARIOS OA-61, OA-62) |
| `AskStuckWith(task, before)` | `AskStuck` that first runs `before` in the same transaction: the scheduler's move to `needs_owner` and the question land together (SCENARIOS OA-16) |
| `CloseStale(task)` | closes the open `stuck` questions of a task that is no longer stuck, and every open question of a `done` or `canceled` one, with `no longer stuck: <task> is <state>`, logged as `question_answered`; it returns whether it closed one (SCENARIOS OA-18) |
| `AutoAnswer(question)` | refuses while the project's [owner settings](autopilot.md#owner-settings) do not read (AU-25); otherwise answers an open `stuck`, `blocker` or `parked` question with its recommended option as `fanin` ([blocker and parked](autopilot.md#blocker-and-parked-answers)) when the [autopilot class table](autopilot.md#classes) makes it routine and that option is one of the row's, and no [limit on self-help](autopilot.md#per-task) is hit (`AutoAnswer` takes the project's `owner.Limits`; a hit names itself in the question's text and sends one note); it runs the option's command with reason `fanin answered question <id>` and logs `auto_answered` (`auto-answered <task>: <option>`, naming the question's run, else the task's latest) in the same transaction, which also stores a `pending` [decision](autopilot.md#routine-fanin-decides-by-the-recommendation-and-records-it) by `fanind` (AU-3). Under the policy `ask` it is `ErrPolicyAsk` and writes nothing (AU-5). A question of a cause `other`, a high-impact label or an owner-only class, or recommending an option of no row (`cancel`, `release`, `mark done`, ...), is `ErrAutoRefused`, stays open and logs `auto_refused` with its `class` and `question`, once per question (SCENARIOS OA-23..OA-25, AU-2, AU-4, AU-7 to AU-10) |
| `Decisions(openOnly)` | lists the worker decisions `fanin_decide` recorded, or with `openOnly` only the unsettled ones (`pending`, legacy `open`), important ones first, each group oldest first (SCENARIOS OA-42, OA-46) |
| `DecisionsPage(query)` | one page of the decisions log, newest first, filtered by project, state and text, with the count of the matches and the cursor of the next page (SCENARIOS AC-35) |
| `TaskDecisions(task)` | every decision of a task in any state, oldest first; a pending one carries the task's PR and `SpecMissing` while the PR's blocker ledger holds an open `fanind-decision-spec` blocker (SCENARIOS AC-36) |
| `ConfirmDecision(id)`, `ConfirmDecisions(ids)` | kept for an early confirm of pending decisions; no route or screen calls them since the owner no longer confirms (SCENARIOS OA-56) |
| `OverturnDecision(id, text)` | marks a `pending`, legacy `open` or `confirmed` decision `overturned` with the correction (`overturned` and `void` are `ErrDecisionResolved`). While a pending decision's latest run is live (a worker is attached) the correction is delivered to that worker as a prompt; else, and always for a confirmed one, a follow-up task is queued on the project through `FollowUps` and linked on the decision (`ErrNoFollowUps` when the daemon has none). A failed delivery or queue records nothing; an empty text is `ErrInvalidAnswer`, a resolved decision `ErrDecisionResolved` (SCENARIOS OA-43, OA-44). Both the delivered correction and the follow-up's text end with `owner.SpecUpdate`: update the spec or concept document of the affected feature to the corrected behaviour in the same PR (SCENARIOS OA-65) |
| `LiftHold(id)` | lifts an active hold (SCENARIOS MG-4) |
| `SetCIHoldFix(hold, fix)` | points the active ci hold at the unfinished task `fix` of its project instead of its fix task and appends `hold_set`, which arms the timer for the new task. An unknown hold or task is `ErrNotFound`; a hold of another kind, a task of another project, a finished one or one another ci hold has is `ErrBadFixTask` (SCENARIOS MG-8) |
| `AddCIHold(project, fix, reason)` | opens a `ci` hold on a red base that no merge held, naming the unfinished task `fix` of the project as its fix task; returns the hold ID. A fix task of another project, a finished one or one that already has a ci hold is `ErrBadFixTask` (SCENARIOS MG-8) |
| `Pause(project)` | sets the one-shot pause flag; the scheduler's `Tx.ConsumePause` stops before the next worker and marks the flag consumed; the project stays stopped, across a restart too, until `Resume` (SCENARIOS FP-2, CH-3). Returns false when already set or stopped |
| `Resume(project)` | clears the flag |

### Worker decisions

A worker decision (`fanin_decide`, [worker contract](worker-contract.md#decide)) is owned by the spec of its PR, not
by an owner review queue (owner decision 2026-12-17). Its states (`model.DecisionState`):

| State | Set by | Meaning |
|---|---|---|
| `pending` | `Tx.AddDecision` | recorded; the task's PR has not merged yet |
| `confirmed` | the merge (`Tx.ConfirmMergedDecisions` in the merge transaction of `afterMerge` and `mergedOutside`; `resolved_by` `merge`, `pr` the PR number), the owner's early confirm, or the startup confirm of legacy `open` ones (`resolved_by` `migration`) | the chosen behaviour is in the merged spec |
| `void` | the task's move to `done` or `canceled` without a merge (`resolved_by` `task_end`, same transaction as the state change) | the decision never landed; `failed` is not an end, since a failed task can be queued again |
| `overturned` | the owner's overturn | corrected by a live prompt or a follow-up task |
| `open` | decisions recorded before migration 0101 | legacy: each store `Open` confirms the remaining ones by `migration`, one `decision_reviewed` each, and logs the count |

- The merge confirms every `pending`, legacy `open` and `void` decision of the task (a failed task that was voided
  then queued again and merged gets its decisions confirmed); an `overturned` one stays (SCENARIOS OA-96). Each
  confirm or void appends `decision_reviewed` ("decision <id> confirmed by merge of PR #<n>", "decision <id> void by
  task_end").
- A task that ends without a merge leaves no decision unsettled (SCENARIOS OA-97).
- No owner surface counts a decision as an owner item (SCENARIOS OA-99): `fanin wait --owner` skips `worker_decided`,
  the notifications send nothing for it, `fanin overview` has no decision section, and the snapshot carries no decisions and the web UI has no count, no Confirm and no
  Accept all (UI-R17, UI-R19). `fanin decision list` and `overturn` stay; the confirm routes answer 410 (OA-56).

The owner's [settings](autopilot.md#owner-settings) for the policy and limits are stored and shown (AU-23 to AU-25).
The scheduler offer of the other routine classes, the enforcement of the policy and the per-run limits, away and the digest are
specified, not built: [autopilot](autopilot.md).

## Waiting

`GET /api/v1/wait?owner=true&after=<seq>` returns one `wire.Event` and ends (SCENARIOS WA-2). Without `after` (or
`Last-Event-ID`) it waits for events after the newest one. With `owner=true` only the events in
`owner.AttentionEvents` count: `question_asked`, `result_reported`, `hold_set`, `hook_failed`,
`pause_consumed`, `merged`, `verify_maintain_skipped` (VF-29); `worker_decided` is not one of them (OA-99). A `question_asked` whose question is closed by then is skipped (WA-7). It waits on `Store.Changed()` and the request context; nothing polls.

## Confirmation of go and cancel

`go` and `cancel` with the owner token act in two steps ([ADR-0023](../adr/0023-two-step-confirmation-with-a-separate-credential.md)). The owner token only asks; the confirm token
(`owner_confirm_token_env`, a variable that differs from the owner token's) approves. `resume`, `answer`, `release` and the
other commands stay immediate.

- **Request** (OA-68): `RequestGo` and `RequestCancel` run the checks of the command and store a `confirmations` row
  `pending` with `expires_at = now + model.ConfirmationTTL` (15 minutes, on the store's injected clock) and append
  `confirmation_requested` on the task. The same request while one is pending returns that row. A request the command
  would refuse is refused the same way (409/404) and stores nothing.
- **Head of a go** (OA-106): `RequestGo` also stores the PR and the full head commit fanind knows now
  (`Tx.CurrentPR`: the head the scheduler last gated, else the latest verdict's head, and that verdict's PR). A task
  without a known PR and head is `ErrHeadUnknown` (409) and stores nothing, and so is one whose gated head and latest
  verdict head differ: the gate still reads the new head, and the go is asked for after its verdict. A go for another head is another request,
  a new row. Approve reads `Tx.CurrentPR` again inside its transaction, the store's facts and no forge call: a gated or
  verdict head that differs from the stored one, or another PR, closes the row `denied` and is `ErrHeadMoved`, naming
  both short heads; neither head known is `ErrHeadUnknown`, also closing the row. Both wrap `ErrNotReady` (409). The
  applied `owner_go` carries the stored head, so the scheduler merges no other head on it (MG-34).
- **Owner-path go** (OA-107): when the latest verdict of the task, read on the server in the approve transaction, has
  the reason `guarded_path` (gate cause `owner`: an owner path of QL-16 or a loosened guard of QL-6; `needsGo` records
  it on the ready-for-go verdict), the go needs the web UI's signed-in confirm session (`model.ConfirmBySession`, the
  confirm cookie without a bearer). The bare confirm token (`model.ConfirmByToken`) is `ErrConfirmSession` (403,
  naming the session); the row stays `pending`, so the owner approves the same head from the confirm page. The gate
  reads the owner paths only of a head that is otherwise green, so before the ready verdict nobody knows whether the go
  needs the session, and the token also needs the latest verdict to be ready for the go on the stored head, and recorded since the task last left
  `gating` (`CurrentPR.Ready`, MG-55; a verdict from before a resume says nothing about the owner paths now): before that it is the same
  `ErrConfirmSession`, the row stays `pending`, and the token works once the ready verdict is there. A moved or unknown
  head and a task out of `gating` are checked first and close the row whoever approves. Cancels and every other go stay
  confirmable by the token. `Approve(id, by)` takes `by` from the route's authentication, never from
  the request body. A go the session approves before the ready verdict binds the head but covers no owner finding: the
  owner is asked again when the head turns out to have one (MG-51), and it ends when the gate gives a verdict after it
  or the head changes (MG-52, [sched-merge](sched-merge.md)).
- **The `Go` answer of a gated question** (OA-107) carries only the owner token, so it is refused with the same
  `ErrConfirmSession` (403) when the latest verdict is `guarded_path` or is not ready for the go on the question's head
  (`sessionReason`, shared with Approve, read in the answer's transaction). Nothing is recorded and the question stays
  open; the error names `fanin go <task>` and the confirm session. The `Go` option of such a question says so too.
- **Approve** (OA-68, OA-70, OA-71, OA-72): one store transaction reads the row and applies it. A row that is not
  `pending` is `ErrConfirmClosed`; a row at or past `expires_at` is closed `expired` and is `ErrConfirmExpired`; a task
  that no longer passes the command's check closes the row `denied` (`closed_reason` names the check) and returns the
  command's own error (`ErrNotReady`, `ErrNotCancellable`, `ErrBadReplacement`). Otherwise the row closes `approved` and
  the go (`owner_go`) or cancel (`task_cancelled`, with the stored reason, replacement and cascade) runs in the same
  transaction, so a crash leaves either both or neither. Every close appends `confirmation_closed` (`<id> <status>: <why>`).
  Approving twice therefore applies once; a failed write of the approve leaves the row pending and no effect (OA-108).
- **Deny** closes a pending row `denied`, applying nothing.
- Pending rows are store rows: they survive a restart (OA-74). A pending row past its expiry reads as `expired`.
- **Callers** (OA-76..OA-79): `fanin go` and `fanin task cancel` print the pending id; `fanin confirm <id>` and
  `fanin deny <id>` answer it with the confirm token from `FANIN_CONFIRM_TOKEN`, and `--confirm` asks and approves in
  one command ([operation](../../user/operation.md)). `fanin_go` and `fanin_cancel` only ask and say that the owner
  approves ([owner-mcp](owner-mcp.md)); there is no approve tool. The web UI approves with its confirm cookie
  ([ui](ui.md#pending-confirmations-scenarios-ui-r42), [ADR-0024](../adr/0024-web-ui-confirm-session-cookie.md)). In the snapshot a task with a
  pending confirmation has the attention `confirm` (owner) and the stage `owner` (UI-37).
- **Fail closed** (OA-73): without a confirm token, or with a store that cannot be written, `go` and `cancel` answer 500
  and store nothing; there is no direct path.
- **Origin, reminder and dismissal** (UT-1, UT-2): a row also holds `requested_by` (`web`, `cli`, `mcp`, `api`;
  an empty origin is `api`), `approves_now`, `reminded_at` and `dismissed_at`. A request that meets an identical
  pending row returns it unchanged, so the first asker stays, with `Created` false. `Store.ShownConfirmations` lists
  the pending rows, the next to expire first, then each row expired for less than `model.ConfirmationShown` (24 hours;
  from `expires_at` on, stored `pending` or `expired`) that is not dismissed and has no newer row of the same action
  and task, the latest first. `Tx.DismissConfirmation` hides an expired row without changing its status (otherwise
  `model.ErrConfirmationNotExpired`); a second dismiss keeps the first time. `Store.DueConfirmationReminders` lists
  the pending rows within `model.ConfirmReminderLead` (5 minutes) of expiry without a `reminded_at`, leaving out a
  request with that long or less to run; `Tx.MarkConfirmationReminded` records the reminder (unknown id:
  `ErrNotFound`). No caller reads these lists or sends a reminder yet.
- **Asker** (UT-3): `RequestGo` and `RequestCancel` take a `model.ConfirmAsk` (`Origin`, `ApprovesNow`) and put it
  into the row; `confirmation_requested` carries it as the attrs `origin` and `approves_now` (`true`/`false`). The API
  reads both from the optional body and passes `api` when no origin is given; no client, CLI, MCP or web caller sends
  one yet. The answer's `created` says whether this request stored the row. Both values are information only: they
  grant nothing and skip no check, and the confirm token alone approves.
- *Target (approved 2026-12-22, not built; [target](ui.md#target-inbox-work-report-ask-approved-2026-12-22-not-built),
  UT-1 to UT-8, UT-16, UT-17):* the web sheet and `--confirm` send their origin and `approves_now` when the asker
  approves in the same step. A request without `approves_now` sends a push at once; every pending request sends one
  reminder five minutes before it expires (`model.ConfirmReminderLead`), both also while the owner is away, because of
  the 15 minutes, which stay. An expired row stays readable for 24 hours (`model.ConfirmationShown`) until the owner
  dismisses it or asks again; asking again is a new request with the same reason, replacement and cascade. Each row
  carries its `title`, `effects`, `dependents` and `verb`, built by the daemon from what the command will do, and `GET
  /api/v1/confirmations/session` says whether this browser holds the approval cookie.
